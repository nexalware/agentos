package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Kinds of access a call can need beyond what its agent already has.
const (
	NeedChange  = "change"
	NeedDelete  = "delete"
	NeedSecret  = "secret"
	NeedSystem  = "system"
	NeedNetwork = "network"
	NeedInstall = "install"
	NeedCommand = "command"
)

// Need is one thing a call needs that the person must allow first.
//
// Fields:
//
//	Kind: One of the Need kinds.
//	Place: The real folder it is about, or the program for NeedCommand; empty for NeedNetwork and NeedInstall.
//	Words: What the person is asked to allow, in plain words, e.g. "change files in ~/Videos".
type Need struct {
	Kind  string
	Place string
	Words string
}

// everyTime reports whether a need is asked about on every call, never allowed for the rest of a run.
func (n Need) everyTime() bool {
	return n.Kind == NeedSecret || n.Kind == NeedSystem || n.Kind == NeedInstall
}

// approvedKey marks a context whose call the person approved.
type approvedKey struct{}

// Approved returns a context for a call the person approved, so it may do what its needs named.
func Approved(ctx context.Context) context.Context {
	return context.WithValue(ctx, approvedKey{}, true)
}

// approved reports whether the person approved this call.
func approved(ctx context.Context) bool {
	v, _ := ctx.Value(approvedKey{}).(bool)
	return v
}

var (
	secretNames   = regexp.MustCompile(`(?i)^(\.env(\..+)?|.+\.(pem|key|p12|pfx|jks|keystore|kdbx|ppk)|id_(rsa|dsa|ecdsa|ed25519)|\.netrc|\.npmrc|\.pypirc|\.git-credentials|\.htpasswd|credentials(\.json)?|.*secrets?\.(json|ya?ml|toml))$`)
	notSecret     = regexp.MustCompile(`(?i)^\.env\.(example|sample|template|dist)$`)
	secretFolders = []string{".ssh", ".aws", ".gnupg", ".kube", ".password-store", ".docker"}
	secretHomes   = []string{"Library/Keychains", ".config/gh", ".local/share/keyrings", "Library/Cookies",
		"Library/Application Support/Google/Chrome", "Library/Application Support/Firefox",
		"Library/Application Support/BraveSoftware", ".mozilla", ".config/google-chrome", ".config/chromium"}
)

// systemFolders are where the operating system and installed programs live.
func systemFolders() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/System", "/usr", "/bin", "/sbin", "/etc", "/private/etc", "/private/var/db", "/Library", "/Applications", "/opt", "/cores"}
	case "windows":
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		return []string{root, os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramData")}
	}
	return []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/boot", "/opt", "/var", "/root", "/sys", "/proc", "/dev", "/snap"}
}

// Session is what one run may touch on this computer: its starting folder, what the person allowed for
// the rest of the run, and its background commands. Every agent and helper of the run shares it.
//
// Fields:
//
//	start, shown: The starting folder, with links followed, and as the program gave it.
//	free: Files in the starting folder may be changed without asking; false when it is the home
//	  folder or the whole disk.
//	home: The home folder, with links followed.
//	temp: Temporary folders, where anything may be changed.
//	engine: The engine's own folder, which agents may never change.
//	trash: Where this run's deleted files go.
//	granted: What the person allowed for the rest of the run, by kind; folders cover the folders inside.
//	jobs: Background commands, stopped when the run ends.
//	limit: The only folders the owner lets agents use; empty means no limit.
//	locks: One lock per file being changed, so agents of the run never change a file at the same time.
type Session struct {
	start, shown string
	free         bool
	home         string
	temp         []string
	engine       string
	trash        string
	sandbox      sandboxKind
	limit        []string

	mu      sync.Mutex
	locks   map[string]*sync.Mutex
	granted map[string][]string
	jobs    map[string]*job
	jobSeq  int
	closed  bool
}

// Open starts a session in folder, the folder the program runs in; empty means the engine's folder.
func (m *Module) Open(folder string) (*Session, error) {
	if strings.TrimSpace(folder) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, errors.New("the engine cannot tell which folder it runs in")
		}
		folder = wd
	}
	if !filepath.IsAbs(folder) {
		return nil, fmt.Errorf("folder must be an absolute path, not %q", folder)
	}
	real, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return nil, fmt.Errorf("the folder %s does not exist on this computer", folder)
	}
	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", folder)
	}
	s := &Session{start: real, shown: filepath.Clean(folder), engine: m.dataDir, sandbox: m.sandbox,
		limit: m.Policy().Limit, granted: map[string][]string{}, jobs: map[string]*job{}, locks: map[string]*sync.Mutex{}}
	if home, err := os.UserHomeDir(); err == nil {
		s.home, _ = filepath.EvalSymlinks(home)
	}
	scratch := []string{os.TempDir(), "/tmp"}
	if m.scratch != nil {
		scratch = *m.scratch
	}
	for _, t := range scratch {
		if r, err := filepath.EvalSymlinks(t); err == nil && !slices.Contains(s.temp, r) {
			s.temp = append(s.temp, r)
		}
	}
	s.free = filepath.Dir(real) != real && real != s.home && !s.inSystem(real)
	if s.outside(real) {
		return nil, fmt.Errorf("this program runs in %s, which is outside the folders agents can use on this computer "+
			"(agents_can_only_use in nexalware.toml)", s.tilde(s.shown))
	}
	if m.dataDir != "" {
		_, s.engine = s.resolve(m.dataDir)
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	s.trash = filepath.Join(m.dataDir, "trash", time.Now().Format("2006-01-02-150405")+"-"+hex.EncodeToString(suffix))
	return s, nil
}

// Close stops the run's background commands.
func (s *Session) Close() {
	s.mu.Lock()
	s.closed = true
	jobs := make([]*job, 0, len(s.jobs))
	for _, j := range s.jobs {
		jobs = append(jobs, j)
	}
	s.mu.Unlock()
	for _, j := range jobs {
		j.stop()
	}
}

// Start is the starting folder as the model sees it, e.g. ~/project.
func (s *Session) Start() string {
	return s.tilde(s.shown)
}

// Missing returns the needs the person has not allowed for the rest of the run.
func (s *Session) Missing(needs []Need) []Need {
	s.mu.Lock()
	defer s.mu.Unlock()
	var missing []Need
	for _, n := range needs {
		if n.everyTime() || !s.covered(n) {
			missing = append(missing, n)
		}
	}
	return missing
}

// Grant allows needs for the rest of the run; needs asked about every time are skipped.
func (s *Session) Grant(needs []Need) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range needs {
		if !n.everyTime() && !s.covered(n) {
			s.granted[n.Kind] = append(s.granted[n.Kind], n.Place)
		}
	}
}

// covered reports whether a need was allowed for the rest of the run; s.mu is held.
func (s *Session) covered(n Need) bool {
	for _, place := range s.granted[n.Kind] {
		switch n.Kind {
		case NeedChange, NeedDelete:
			if inside(place, n.Place) {
				return true
			}
		default:
			if place == n.Place {
				return true
			}
		}
	}
	return false
}

// grantedFolder returns the folder allowed for kind that holds path, or "".
func (s *Session) grantedFolder(kind, path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, place := range s.granted[kind] {
		if inside(place, path) {
			return place
		}
	}
	return ""
}

// changeFolders lists every folder commands may change: the starting folder when free, temporary
// folders, and the folders the person allowed.
func (s *Session) changeFolders() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var folders []string
	if s.free {
		folders = append(folders, s.start)
	}
	folders = append(folders, s.temp...)
	return append(folders, s.granted[NeedChange]...)
}

// networkAllowed reports whether commands may use the internet for the rest of the run.
func (s *Session) networkAllowed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.granted[NeedNetwork]) > 0
}

// resolve turns a path from the model into an absolute path as shown and the real path it leads to,
// with links followed as far as the path exists.
func (s *Session) resolve(name string) (shown, real string) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		name = s.shown
	case name == "~" || strings.HasPrefix(name, "~/"):
		if home, err := os.UserHomeDir(); err == nil {
			name = filepath.Join(home, name[1:])
		}
	case !filepath.IsAbs(name):
		name = filepath.Join(s.shown, name)
	}
	shown = filepath.Clean(name)
	current, rest := shown, ""
	for {
		if r, err := filepath.EvalSymlinks(current); err == nil {
			return shown, filepath.Join(r, rest)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return shown, shown
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
	}
}

// tilde writes a path with the home folder as ~, so the person's account name is never sent to a model.
func (s *Session) tilde(path string) string {
	home, _ := os.UserHomeDir()
	for _, h := range []string{home, s.home} {
		if h == "" {
			continue
		}
		if path == h {
			return "~"
		}
		if rel, err := filepath.Rel(h, path); err == nil && filepath.IsLocal(rel) {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return path
}

// secret reports whether a real path usually holds keys or passwords.
func (s *Session) secret(real string) bool {
	base := filepath.Base(real)
	if secretNames.MatchString(base) && !notSecret.MatchString(base) {
		return true
	}
	for _, part := range strings.Split(filepath.ToSlash(real), "/") {
		if slices.Contains(secretFolders, part) {
			return true
		}
	}
	if s.home != "" {
		for _, h := range secretHomes {
			if inside(filepath.Join(s.home, h), real) {
				return true
			}
		}
	}
	return false
}

// engineFile reports whether a real path is the engine's own: its folder, settings or keys.
func (s *Session) engineFile(real string) bool {
	if s.engine != "" && inside(s.engine, real) {
		return true
	}
	for _, part := range strings.Split(filepath.ToSlash(real), "/") {
		if part == ".nexalware" || part == "nexalware.toml" {
			return true
		}
	}
	return false
}

// inSystem reports whether a real path is in a system folder.
func (s *Session) inSystem(real string) bool {
	for _, f := range systemFolders() {
		if f != "" && inside(f, real) {
			return true
		}
	}
	return false
}

// outside reports whether a real path is outside the folders the owner lets agents use.
func (s *Session) outside(real string) bool {
	if len(s.limit) == 0 || s.inTemp(real) {
		return false
	}
	return !slices.ContainsFunc(s.limit, func(f string) bool { return inside(f, real) })
}

// refuseOutside is the error for a path outside the owner's folders.
func (s *Session) refuseOutside(shown string) error {
	return fmt.Errorf("%s is outside the folders agents can use on this computer, so it was not used. "+
		"The computer's owner set this in nexalware.toml (agents_can_only_use); tell the person", s.tilde(shown))
}

// lock holds the files at these real paths until the returned function is called, so no other agent
// of the run changes them meanwhile. Files are locked in order, so two agents never wait on each other.
func (s *Session) lock(paths ...string) func() {
	sorted := slices.Clone(paths)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	held := make([]*sync.Mutex, 0, len(sorted))
	for _, p := range sorted {
		s.mu.Lock()
		l, ok := s.locks[p]
		if !ok {
			l = &sync.Mutex{}
			s.locks[p] = l
		}
		s.mu.Unlock()
		l.Lock()
		held = append(held, l)
	}
	return func() {
		for _, l := range held {
			l.Unlock()
		}
	}
}

// inTemp reports whether a real path is in a temporary folder.
func (s *Session) inTemp(real string) bool {
	return slices.ContainsFunc(s.temp, func(t string) bool { return inside(t, real) })
}

// forReading checks a path the agent wants to read: it returns the real path and what must be allowed.
func (s *Session) forReading(name string) (string, string, []Need, error) {
	shown, real := s.resolve(name)
	if s.engineFile(real) {
		return "", "", nil, fmt.Errorf("%s belongs to the engine, so agents may not open it", s.tilde(shown))
	}
	if s.outside(real) {
		return "", "", nil, s.refuseOutside(shown)
	}
	if s.secret(real) {
		return shown, real, []Need{{Kind: NeedSecret, Place: real, Words: "read " + s.tilde(shown) + ", which usually holds keys or passwords"}}, nil
	}
	return shown, real, nil, nil
}

// forChanging checks a path the agent wants to change or delete: it returns the real path, the folder
// that bounds the change, and what must be allowed.
func (s *Session) forChanging(name, kind string) (shown, real, bound string, needs []Need, err error) {
	shown, real = s.resolve(name)
	folder := filepath.Dir(real)
	verb := "change files in " + s.tilde(filepath.Dir(shown))
	if kind == NeedDelete {
		verb = "delete " + s.tilde(shown)
	}
	switch {
	case s.engineFile(real):
		return "", "", "", nil, fmt.Errorf("%s belongs to the engine, so agents may not change it", s.tilde(shown))
	case filepath.Dir(real) == real || real == s.home || real == s.start:
		return "", "", "", nil, errors.New("name a file or folder inside a folder, not a whole folder like this one")
	case s.outside(real):
		return "", "", "", nil, s.refuseOutside(shown)
	case s.secret(real):
		return shown, real, folder, []Need{{Kind: NeedSecret, Place: real, Words: verb + ", which usually holds keys or passwords"}}, nil
	case s.inSystem(real):
		return shown, real, folder, []Need{{Kind: NeedSystem, Place: folder, Words: verb + ", a system folder"}}, nil
	case kind == NeedChange && s.inTemp(real):
		return shown, real, folder, nil, nil
	case kind == NeedChange && s.free && inside(s.start, real):
		return shown, real, s.start, nil, nil
	}
	if granted := s.grantedFolder(kind, real); granted != "" {
		return shown, real, granted, []Need{{Kind: kind, Place: folder, Words: verb}}, nil
	}
	return shown, real, folder, []Need{{Kind: kind, Place: folder, Words: verb}}, nil
}

// allowed checks, as a call runs, that everything it needs was allowed for the run or approved for
// this call.
func (s *Session) allowed(ctx context.Context, needs []Need) error {
	if approved(ctx) {
		return nil
	}
	if missing := s.Missing(needs); len(missing) > 0 {
		return fmt.Errorf("this needs the person's approval first: %s", missing[0].Words)
	}
	return nil
}

// inside reports whether target is base or under it.
func inside(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}
