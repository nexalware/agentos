package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/nexalware/agentos/engine/internal/modules/tools"
)

const searxngUsage = `usage: nexalware agentos searxng <command>

  install    download SearXNG (about 200 MB, with Docker) and start it: free, private web search for agents
  start      start it again
  stop       stop it
  status     say whether agents can search with it
  remove     stop it and delete it`

const (
	searxngContainer = "nexalware-searxng"
	searxngImage     = "docker.io/searxng/searxng:latest"
)

// searxngCommand runs nexalware agentos searxng.
func searxngCommand(args []string) error {
	if len(args) != 1 {
		fail(searxngUsage)
	}
	switch args[0] {
	case "install":
		return installSearXNG(os.Stdout)
	case "start", "stop":
		if err := docker(os.Stdout, args[0], searxngContainer); err != nil {
			return err
		}
		fmt.Println("SearXNG " + map[string]string{"start": "started.", "stop": "stopped."}[args[0]])
		return nil
	case "status":
		return searxngStatus(os.Stdout)
	case "remove":
		if err := docker(os.Stdout, "rm", "-f", searxngContainer); err != nil {
			return err
		}
		fmt.Println("SearXNG was removed. Its settings stay in .nexalware/searxng.")
		return nil
	case "help", "-h", "--help":
		fmt.Println(searxngUsage)
		return nil
	}
	fail(searxngUsage)
	return nil
}

// docker runs one docker command, explaining when Docker is missing.
func docker(out io.Writer, args ...string) error {
	if _, err := exec.LookPath("docker"); err != nil {
		return errors.New("SearXNG runs in Docker, which is not on this computer. Install Docker Desktop (or Docker Engine on Linux), then try again")
	}
	cmd := exec.Command("docker", args...)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker %s did not work; is Docker running?", args[0])
	}
	return nil
}

// installSearXNG writes SearXNG's settings, downloads it and starts it on this computer only.
func installSearXNG(out io.Writer) error {
	dir, err := filepath.Abs(filepath.Join(stateDir, "searxng"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	settings := filepath.Join(dir, "settings.yml")
	if _, err := os.Stat(settings); errors.Is(err, os.ErrNotExist) {
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		text := "use_default_settings: true\nserver:\n  secret_key: \"" + hex.EncodeToString(key) + "\"\n  limiter: false\n" +
			"  image_proxy: false\nsearch:\n  safe_search: 1\n  formats:\n    - html\n    - json\n"
		if err := os.WriteFile(settings, []byte(text), 0o600); err != nil {
			return err
		}
	}
	fmt.Fprintln(out, "Downloading SearXNG with Docker (about 200 MB). It will run on this computer only, at "+tools.SearXNGAddress+".")
	if err := docker(out, "pull", searxngImage); err != nil {
		return err
	}
	_ = exec.Command("docker", "rm", "-f", searxngContainer).Run()
	if err := docker(io.Discard, "run", "-d", "--name", searxngContainer, "--restart", "unless-stopped",
		"-p", "127.0.0.1:8888:8080", "-v", dir+":/etc/searxng", searxngImage); err != nil {
		return err
	}
	for range 30 {
		if searxngWorks() == nil {
			fmt.Fprintln(out, "SearXNG is ready. Agents with toolbox.web_search use it when no model of yours can search the web.")
			return nil
		}
		time.Sleep(time.Second)
	}
	return errors.New("SearXNG started but does not answer yet; check again with: nexalware agentos searxng status")
}

// searxngStatus says whether agents can search with SearXNG.
func searxngStatus(out io.Writer) error {
	if err := searxngWorks(); err != nil {
		fmt.Fprintf(out, "SearXNG is not answering at %s (%v).\nInstall it with: nexalware agentos searxng install, or start it with: nexalware agentos searxng start\n", tools.SearXNGAddress, err)
		return shownError{err}
	}
	fmt.Fprintf(out, "SearXNG is running at %s; agents can search the web with it.\n", tools.SearXNGAddress)
	return nil
}

// searxngWorks makes one small search.
func searxngWorks() error {
	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Get(tools.SearXNGAddress + "/search?q=nexalware&format=json")
	if err != nil {
		return errors.New("no answer")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("it answered %d", res.StatusCode)
	}
	return nil
}
