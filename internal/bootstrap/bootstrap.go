// Package bootstrap drives the official obsidian-headless CLI (ob) to log
// in, connect each configured vault, and keep vaults continuously synced.
package bootstrap

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dakotahp/crystal-cove/internal/config"
)

const (
	initialBackoff = time.Second
	maxBackoff     = time.Minute
	// stableRunThreshold is how long a sync process must run before its
	// next failure resets the restart backoff.
	stableRunThreshold = time.Minute
)

// Bootstrapper runs ob commands for the configured account and vaults.
type Bootstrapper struct {
	cfg *config.Config
	log *slog.Logger

	// binary is the ob executable name, overridable in tests.
	binary string
	// syncOutput receives stdout/stderr of long-running sync processes.
	syncOutput io.Writer
	// sleep waits for d or until ctx is done, injectable in tests.
	sleep func(ctx context.Context, d time.Duration)
	// stableRun is how long a sync process must live before its next
	// failure resets the restart backoff, shortened in tests.
	stableRun time.Duration
	// now and watchdog timings are injectable for deterministic health tests.
	now           func() time.Time
	watchdogAfter time.Duration
	watchdogPoll  time.Duration

	healthMu   sync.RWMutex
	syncStates map[string]*syncState
	outputMu   sync.Mutex
}

// New returns a Bootstrapper for cfg that executes "ob" from PATH.
func New(cfg *config.Config, log *slog.Logger) *Bootstrapper {
	return &Bootstrapper{
		cfg:        cfg,
		log:        log,
		binary:     "ob",
		syncOutput: os.Stdout,
		sleep:      sleepCtx,
		stableRun:  stableRunThreshold,
		now:        time.Now,

		watchdogAfter: defaultWatchdogAfter,
		watchdogPoll:  defaultWatchdogPoll,
		syncStates:    make(map[string]*syncState, len(cfg.Vaults)),
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// VaultPath returns the local directory a vault syncs into.
func (b *Bootstrapper) VaultPath(v config.Vault) string {
	return filepath.Join(b.cfg.VaultsDir, v.Name)
}

// Login authenticates the Obsidian account.
func (b *Bootstrapper) Login(ctx context.Context) error {
	if b.cfg.ObsidianAuthToken != "" {
		// ob login with credentials signs out and replaces any existing
		// session token, so logging in here would revoke the configured one.
		b.log.Info("using OBSIDIAN_AUTH_TOKEN, skipping ob login")
		return nil
	}
	b.log.Info("logging in to Obsidian", "email", b.cfg.Email)
	args := []string{"login", "--email", b.cfg.Email, "--password", b.cfg.Password}
	if err := b.runOb(ctx, args, []string{"--password"}); err != nil {
		if strings.Contains(err.Error(), "2FA code") {
			return fmt.Errorf("ob login failed: this account has MFA enabled, which cannot be answered in a container; "+
				"run ob login once by hand and set OBSIDIAN_AUTH_TOKEN to the resulting token: %w", err)
		}
		return fmt.Errorf("ob login failed: %w", err)
	}
	return nil
}

// SyncedConfigs are the vault settings categories the server downloads.
// core-plugin-data holds each core plugin's settings file, such as the
// Daily notes plugin's .obsidian/daily-notes.json.
const SyncedConfigs = "core-plugin-data"

// SetupVaults connects every configured vault to its local directory. Any
// failure is fatal: a misconfigured vault should stop the container.
func (b *Bootstrapper) SetupVaults(ctx context.Context) error {
	for _, v := range b.cfg.Vaults {
		path := b.VaultPath(v)
		if err := os.MkdirAll(path, 0o750); err != nil {
			return fmt.Errorf("creating vault directory %q: %w", path, err)
		}
		b.log.Info("connecting vault", "vault", v.Name, "path", path, "device", b.cfg.DeviceName)
		args := []string{
			"sync-setup",
			"--vault", v.Name,
			"--path", path,
			"--device-name", b.cfg.DeviceName,
		}
		if v.Password != "" {
			args = append(args, "--password", v.Password)
		}
		if err := b.runOb(ctx, args, []string{"--password"}); err != nil {
			if strings.Contains(err.Error(), "Password not provided") {
				return fmt.Errorf("ob sync-setup failed for vault %q: the vault is end-to-end encrypted; "+
					"set OBSIDIAN_VAULT_PASSWORD, or give this vault its own password as %s:password in OBSIDIAN_VAULTS: %w",
					v.Name, v.Name, err)
			}
			return fmt.Errorf("ob sync-setup failed for vault %q: %w", v.Name, err)
		}
		// sync-setup saves no config categories, which turns config syncing
		// off, so without this the Daily notes settings never arrive.
		configArgs := []string{"sync-config", "--path", path, "--configs", SyncedConfigs}
		if err := b.runOb(ctx, configArgs, nil); err != nil {
			return fmt.Errorf("ob sync-config failed for vault %q: %w", v.Name, err)
		}
	}
	return nil
}

// SyncContinuously runs one "ob sync --continuous" process per vault,
// restarting crashed processes with exponential backoff, until ctx is done.
func (b *Bootstrapper) SyncContinuously(ctx context.Context) {
	var wg sync.WaitGroup
	for _, v := range b.cfg.Vaults {
		wg.Add(1)
		go func(v config.Vault) {
			defer wg.Done()
			b.superviseVault(ctx, v)
		}(v)
	}
	wg.Wait()
}

func (b *Bootstrapper) superviseVault(ctx context.Context, v config.Vault) {
	backoff := initialBackoff
	for ctx.Err() == nil {
		b.log.Info("starting continuous sync", "vault", v.Name)
		start := time.Now()
		err := b.runContinuousSync(ctx, v)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) >= b.stableRun {
			backoff = initialBackoff
		}
		b.log.Warn("continuous sync exited, restarting",
			"vault", v.Name, "error", err, "backoff", backoff.String())
		b.sleep(ctx, backoff)
		backoff = min(backoff*2, maxBackoff)
	}
}

func (b *Bootstrapper) runContinuousSync(ctx context.Context, v config.Vault) error {
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(childCtx, b.binary, "sync", "--continuous", "--path", b.VaultPath(v)) // #nosec G204 -- fixed binary, arguments passed without a shell
	cmd.Env = obEnv()
	output := b.observedSyncOutput(v.Name)
	defer output.flush()
	cmd.Stdout = output
	cmd.Stderr = output
	b.syncStarted(v.Name)
	defer b.syncStopped(v.Name)

	done := make(chan error, 1)
	go func() { done <- cmd.Run() }()
	ticker := time.NewTicker(b.watchdogPoll)
	defer ticker.Stop()

	for {
		select {
		case err := <-done:
			return err
		case <-ticker.C:
			if !b.syncStale(v.Name, b.watchdogAfter) {
				continue
			}
			b.log.Warn("sync heartbeat stale, restarting child", "vault", v.Name,
				"max_age", b.watchdogAfter.String())
			cancel()
			err := <-done
			if err == nil {
				return fmt.Errorf("sync heartbeat stale for %s", b.watchdogAfter)
			}
			return fmt.Errorf("sync heartbeat stale for %s: %w", b.watchdogAfter, err)
		case <-ctx.Done():
			cancel()
			<-done
			return ctx.Err()
		}
	}
}

// runOb executes ob with args, logging the command with the values of the
// flags named in secretFlags redacted.
func (b *Bootstrapper) runOb(ctx context.Context, args, secretFlags []string) error {
	b.log.Debug("running", "command", b.binary, "args", redact(args, secretFlags))
	cmd := exec.CommandContext(ctx, b.binary, args...) // #nosec G204 -- fixed binary, arguments passed without a shell
	cmd.Env = obEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, string(out))
	}
	return nil
}

// serverOnlyEnv names the variables holding secrets that ob never reads
// from the environment. It takes OBSIDIAN_AUTH_TOKEN from there, but
// passwords arrive as arguments, and the MCP token is none of its business.
var serverOnlyEnv = []string{"MCP_AUTH_TOKEN", "OBSIDIAN_PASSWORD", "OBSIDIAN_VAULT_PASSWORD", "OBSIDIAN_VAULTS"}

// obEnv returns this process's environment without serverOnlyEnv.
func obEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(serverOnlyEnv, name)
	})
}

// redact returns a copy of args with the value following each flag in
// secretFlags replaced, safe for logging.
func redact(args, secretFlags []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	for i := 0; i < len(out)-1; i++ {
		for _, flag := range secretFlags {
			if out[i] == flag {
				out[i+1] = "****"
			}
		}
	}
	return out
}
