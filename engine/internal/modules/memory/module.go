package memory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	agentosv1 "github.com/nexalware/agentos/engine/gen/nexalware/agentos/v1"
	"github.com/nexalware/agentos/engine/internal/kernel"
	"github.com/nexalware/agentos/engine/internal/modules/models"
)

// Defaults and bounds of the [memory] section.
const (
	moduleName     = "memory"
	defaultPath    = ".nexalware/agentos.db"
	defaultURLEnv  = "MEMORY_DATABASE_URL"
	defaultKeep    = 1_000
	minKeep        = 10
	maxKeep        = 100_000
	maxThreadBytes = 256
	retryAfter     = 30 * time.Second
)

var agentPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ErrOff is returned by Use when the owner turned memory off.
var ErrOff = errors.New("memory is turned off on this engine")

// Settings is the [memory] section of nexalware.toml.
//
// Fields:
//
//	Store: sqlite (default), postgres, or none.
//	Path: The SQLite file; default .nexalware/agentos.db.
//	URLEnv: The .env variable holding the Postgres address; default MEMORY_DATABASE_URL.
//	MaxMessagesPerThread: The newest messages kept per thread; default 1000.
type Settings struct {
	Store                string `toml:"store"`
	Path                 string `toml:"path"`
	URLEnv               string `toml:"url_env"`
	MaxMessagesPerThread int    `toml:"max_messages_per_thread"`
}

// config is the resolved settings; two equal configs need no reconnect.
type config struct {
	store string
	path  string
	url   string
	keep  int
}

// handle is an open store with the runs using it, so a replaced store closes only once they finish.
type handle struct {
	store   *Store
	users   int
	retired bool
}

// Module is the memory feature of the engine: it opens the owner's store and serves ForgetThread.
type Module struct {
	mu      sync.Mutex
	cfg     config
	current *handle
	lastErr error
	lastTry time.Time
	log     atomic.Pointer[slog.Logger]
}

// NewModule creates the memory module.
func NewModule() *Module {
	m := &Module{}
	m.log.Store(slog.New(slog.DiscardHandler))
	return m
}

// Name returns "memory", which is also its nexalware.toml section.
func (m *Module) Name() string {
	return moduleName
}

// Settings returns an empty [memory] section to decode into.
func (m *Module) Settings() any {
	return &Settings{}
}

// Start applies the settings; the store opens when an agent first needs it, so no file or connection
// exists until memory is used.
func (m *Module) Start(_ context.Context, env kernel.Env) error {
	return m.Reload(env)
}

// Reload applies new settings; runs already using the old store finish with it.
func (m *Module) Reload(env kernel.Env) error {
	cfg, err := resolve(env)
	if err != nil {
		return err
	}
	if env.Log != nil {
		m.log.Store(env.Log)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cfg == m.cfg {
		return nil
	}
	m.retire()
	m.cfg, m.lastErr, m.lastTry = cfg, nil, time.Time{}
	return nil
}

// resolve checks the [memory] section and reads the Postgres address from the environment.
func resolve(env kernel.Env) (config, error) {
	s, _ := env.Settings.(*Settings)
	if s == nil {
		s = &Settings{}
	}
	cfg := config{store: s.Store, path: s.Path, keep: s.MaxMessagesPerThread}
	if cfg.store == "" {
		cfg.store = StoreSQLite
	}
	if cfg.keep == 0 {
		cfg.keep = defaultKeep
	}
	if cfg.keep < minKeep || cfg.keep > maxKeep {
		return config{}, fmt.Errorf("memory.max_messages_per_thread must be between %d and %d", minKeep, maxKeep)
	}
	switch cfg.store {
	case StoreSQLite:
		if cfg.path == "" {
			cfg.path = defaultPath
		}
	case StorePostgres:
		if cfg.path != "" {
			return config{}, errors.New("memory.path is for sqlite only; postgres reads its address from url_env")
		}
		name := s.URLEnv
		if name == "" {
			name = defaultURLEnv
		}
		if env.Getenv != nil {
			cfg.url = env.Getenv(name)
		}
		if cfg.url == "" {
			return config{}, fmt.Errorf("memory.store is postgres, but %s is not set in .env", name)
		}
	case StoreNone:
	default:
		return config{}, fmt.Errorf("memory.store must be sqlite, postgres or none, not %q", cfg.store)
	}
	return cfg, nil
}

// retire stops handing out the current store and closes it once no run uses it; m.mu is held.
func (m *Module) retire() {
	if m.current == nil {
		return
	}
	m.current.retired = true
	if m.current.users == 0 {
		m.current.store.Close()
	}
	m.current = nil
}

// Use returns the store for one run and a release to call when the run is done with it.
func (m *Module) Use(ctx context.Context) (*Store, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg.store == StoreNone || m.cfg.store == "" {
		return nil, nil, ErrOff
	}
	if m.current == nil {
		if m.lastErr != nil && time.Since(m.lastTry) < retryAfter {
			return nil, nil, m.lastErr
		}
		m.lastTry = time.Now()
		store, err := m.open(ctx)
		if err != nil {
			m.lastErr = err
			m.log.Load().Warn("memory store unavailable", "store", m.cfg.store, "error", err)
			return nil, nil, err
		}
		m.lastErr = nil
		m.current = &handle{store: store}
	}
	h := m.current
	h.users++
	var once sync.Once
	return h.store, func() { once.Do(func() { m.release(h) }) }, nil
}

// open connects to the configured store.
func (m *Module) open(ctx context.Context) (*Store, error) {
	if m.cfg.store == StorePostgres {
		return openPostgres(ctx, m.cfg.url, m.cfg.keep)
	}
	return openSQLite(ctx, m.cfg.path, m.cfg.keep)
}

// release ends one run's use of a store.
func (m *Module) release(h *handle) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h.users--
	if h.retired && h.users == 0 {
		h.store.Close()
	}
}

// Register serves ForgetThread.
func (m *Module) Register(r *kernel.Registrar) {
	r.Engine(&rpc{module: m}, "ForgetThread")
}

// Health is degraded while the store cannot be reached.
func (m *Module) Health() kernel.Health {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastErr != nil {
		return kernel.Health{State: kernel.Degraded, Reason: m.lastErr.Error()}
	}
	return kernel.Health{State: kernel.Ready}
}

// Stop closes the store once open runs are done with it.
func (m *Module) Stop(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.retire()
	return nil
}

// CheckThread validates a thread id before it is used as a key.
func CheckThread(thread string) error {
	switch {
	case thread == "":
		return models.Fail(models.CodeInvalidRequest, "memory needs a thread: send labels.thread, e.g. the conversation's id")
	case len(thread) > maxThreadBytes:
		return models.Fail(models.CodeInvalidRequest, "thread must be at most %d bytes", maxThreadBytes)
	}
	return nil
}

// rpc serves ForgetThread.
type rpc struct {
	agentosv1.UnimplementedEngineServer
	module *Module
}

// ForgetThread deletes a thread's history, for one agent or every agent.
func (s *rpc) ForgetThread(ctx context.Context, req *agentosv1.ForgetThreadRequest) (*agentosv1.ForgetThreadResponse, error) {
	if err := CheckThread(req.GetThread()); err != nil {
		return nil, models.ToStatus(err)
	}
	if req.GetAgent() != "" && !agentPattern.MatchString(req.GetAgent()) {
		return nil, models.ToStatus(models.Fail(models.CodeInvalidRequest, "agent name must be 1-64 letters, digits, - or _"))
	}
	store, release, err := s.module.Use(ctx)
	if errors.Is(err, ErrOff) {
		return nil, models.ToStatus(models.Fail(models.CodeMemoryOff, "memory is turned off on this engine ([memory] store = \"none\"), so nothing is stored"))
	}
	if err != nil {
		return nil, models.ToStatus(models.Fail(models.CodeMemoryDown, "the memory store cannot be reached; try again shortly"))
	}
	defer release()
	deleted, err := store.Forget(ctx, req.GetAgent(), req.GetThread())
	if err != nil {
		s.module.log.Load().Error("forget failed", "error", err)
		return nil, models.ToStatus(models.Fail(models.CodeMemoryDown, "the memory store could not delete the thread; try again shortly"))
	}
	s.module.log.Load().Info("thread forgotten", "agent", req.GetAgent(), "messages_deleted", deleted)
	return &agentosv1.ForgetThreadResponse{MessagesDeleted: deleted}, nil
}
