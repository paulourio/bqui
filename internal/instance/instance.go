//go:build unix

// Package instance coordinates single-instance launches per library using an
// advisory file lock and a user-private Unix domain socket.
//
// The first launch acquires the flock and binds the socket; subsequent launches
// for the same library connect, ask the primary to open a new window, and exit
// without initializing AppKit or opening the local database.
package instance

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// CommandNewWindow asks the running instance to open a new window and come
	// to the front.
	CommandNewWindow = "new-window"
	// CommandOpenPrefix prefixes a path-forwarding request ("open\t<path>").
	CommandOpenPrefix = "open\t"

	replyOK  = "ok"
	replyErr = "err"

	// MaxCommandBytes bounds a single IPC request or reply line (> PATH_MAX).
	MaxCommandBytes    = 4096
	maxConcurrentConns = 4
	// maxSunPathBytes stays safely under macOS's 104-byte sockaddr_un.sun_path.
	maxSunPathBytes = 96

	defaultDialTimeout = 2 * time.Second
	defaultIOTimeout   = 3 * time.Second
	dialRetryInterval  = 25 * time.Millisecond
)

// OpenCommand formats an IPC command asking the primary instance to open or
// focus path (a folder or .sql file).
func OpenCommand(path string) (string, error) {
	if path == "" || strings.ContainsAny(path, "\r\n\x00") {
		return "", errors.New("invalid open path")
	}

	cmd := CommandOpenPrefix + path
	if len(cmd)+1 > MaxCommandBytes {
		return "", fmt.Errorf("open command exceeds %d bytes", MaxCommandBytes)
	}

	return cmd, nil
}

// ParseOpenCommand extracts path from an "open\t<path>" IPC command.
func ParseOpenCommand(cmd string) (string, bool) {
	path, ok := strings.CutPrefix(cmd, CommandOpenPrefix)
	if !ok || path == "" || strings.ContainsAny(path, "\r\n\x00") {
		return "", false
	}

	return path, true
}

func isValidCommand(cmd string) bool {
	if cmd == CommandNewWindow {
		return true
	}

	_, ok := ParseOpenCommand(cmd)

	return ok
}

// Options configures Acquire.
type Options struct {
	// Dir holds the lock and socket files. When empty, DefaultDir is used.
	Dir string
	// Key scopes single-instance coordination (for example, "app").
	Key string
	// Command is sent when forwarding to an already-running primary; empty
	// defaults to CommandNewWindow.
	Command string
	// DialTimeout bounds how long a secondary waits to reach the primary socket.
	DialTimeout time.Duration
	// IOTimeout bounds read/write deadlines on each IPC connection.
	IOTimeout time.Duration
}

// Instance holds the primary process's lock file and Unix domain listener.
type Instance struct {
	lockFile  *os.File
	listener  net.Listener
	sockPath  string
	ioTimeout time.Duration

	serveOnce sync.Once
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// DefaultDir returns the per-user cache directory for bqui's instance socket
// (~/Library/Caches/bqui on macOS). Using UserCacheDir ensures Terminal and
// Finder/Dock launches resolve the exact same path regardless of TMPDIR.
func DefaultDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(base, "bqui"), nil
}

// Acquire either claims the primary lock and starts listening on the Unix
// socket (returning inst, forwarded=false, nil), or forwards CommandNewWindow
// to the already-running primary (returning nil, forwarded=true, nil).
func Acquire(opts Options) (*Instance, bool, error) {
	dir := opts.Dir
	if dir == "" {
		var err error
		if dir, err = DefaultDir(); err != nil {
			return nil, false, err
		}
	}

	if opts.DialTimeout <= 0 {
		opts.DialTimeout = defaultDialTimeout
	}

	if opts.IOTimeout <= 0 {
		opts.IOTimeout = defaultIOTimeout
	}

	fwdCmd := opts.Command
	if fwdCmd == "" {
		fwdCmd = CommandNewWindow
	}
	if !isValidCommand(fwdCmd) || len(fwdCmd)+1 > MaxCommandBytes {
		return nil, false, errors.New("invalid instance command")
	}

	lockPath, sockPath, err := resolvePaths(dir, opts.Key)
	if err != nil {
		return nil, false, err
	}

	// Up to two attempts: if a second launch collides with a primary that is
	// exiting right as we dial, the retry cleanly takes over the lock.
	for attempt := range 2 {
		inst, locked, err := tryClaim(lockPath, sockPath, opts.IOTimeout)
		if err != nil {
			return nil, false, err
		}

		if locked {
			return inst, false, nil
		}

		sendErr := sendCommand(sockPath, fwdCmd, opts.DialTimeout, opts.IOTimeout)
		if sendErr == nil {
			return nil, true, nil
		}

		if attempt == 1 {
			return nil, false, sendErr
		}
	}

	return nil, false, errors.New("could not acquire single-instance lock")
}

// SocketPath returns the bound Unix socket path (useful in tests and logs).
func (i *Instance) SocketPath() string {
	if i == nil {
		return ""
	}

	return i.sockPath
}

// Serve accepts incoming IPC commands in a background goroutine until Close is
// called. Each accepted command invokes onCommand synchronously on a bounded
// worker slot; returning nil replies "ok" to the secondary process.
func (i *Instance) Serve(onCommand func(cmd string) error) {
	if i == nil || i.listener == nil {
		return
	}

	i.serveOnce.Do(func() {
		sem := make(chan struct{}, maxConcurrentConns)

		i.wg.Go(func() {
			for {
				conn, err := i.listener.Accept()
				if err != nil {
					if errors.Is(err, net.ErrClosed) {
						return
					}

					continue
				}

				sem <- struct{}{}
				i.wg.Go(func() {
					defer func() { <-sem }()
					i.handleConn(conn, onCommand)
				})
			}
		})
	})
}

func (i *Instance) handleConn(conn net.Conn, onCommand func(cmd string) error) {
	defer func() { _ = conn.Close() }()

	_ = conn.SetDeadline(time.Now().Add(i.ioTimeout))

	line, err := readBoundedLine(conn, MaxCommandBytes)
	if err != nil {
		_, _ = io.WriteString(conn, replyErr+"\n")

		return
	}

	if !isValidCommand(line) || onCommand == nil {
		_, _ = io.WriteString(conn, replyErr+"\n")

		return
	}

	if err := onCommand(line); err != nil {
		_, _ = io.WriteString(conn, replyErr+"\n")

		return
	}

	_, _ = io.WriteString(conn, replyOK+"\n")
}

// Close stops accepting connections, removes the socket file, and releases the
// advisory lock. Safe to call more than once or on a nil receiver.
func (i *Instance) Close() error {
	if i == nil {
		return nil
	}

	var firstErr error

	i.closeOnce.Do(func() {
		if i.listener != nil {
			if err := i.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				firstErr = err
			}
		}

		i.wg.Wait()

		if i.sockPath != "" {
			if err := os.Remove(i.sockPath); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
				firstErr = err
			}
		}

		if i.lockFile != nil {
			_ = unix.Flock(int(i.lockFile.Fd()), unix.LOCK_UN)
			if err := i.lockFile.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	})

	return firstErr
}

func tryClaim(lockPath, sockPath string, ioTimeout time.Duration) (*Instance, bool, error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("opening instance lock: %w", err)
	}

	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()

		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, false, nil
		}

		return nil, false, fmt.Errorf("locking instance file: %w", err)
	}

	// We hold the exclusive lock, so any existing socket on disk is stale.
	if err = os.Remove(sockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()

		return nil, false, fmt.Errorf("removing stale socket: %w", err)
	}

	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "unix", sockPath)
	if err != nil {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()

		return nil, false, fmt.Errorf("listening on instance socket: %w", err)
	}

	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()

		return nil, false, fmt.Errorf("setting instance socket permissions: %w", err)
	}

	return &Instance{
		lockFile:  f,
		listener:  ln,
		sockPath:  sockPath,
		ioTimeout: ioTimeout,
	}, true, nil
}

func sendCommand(sockPath, cmd string, dialTimeout, ioTimeout time.Duration) error {
	deadline := time.Now().Add(dialTimeout)
	var dialer net.Dialer

	var conn net.Conn
	var lastErr error

	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			if lastErr == nil {
				lastErr = errors.New("timed out connecting to running instance")
			}

			return lastErr
		}

		ctx, cancel := context.WithTimeout(context.Background(), rem)
		c, err := dialer.DialContext(ctx, "unix", sockPath)
		cancel()

		if err == nil {
			conn = c

			break
		}

		lastErr = err
		time.Sleep(min(dialRetryInterval, rem))
	}

	defer func() { _ = conn.Close() }()

	_ = conn.SetDeadline(time.Now().Add(ioTimeout))

	if _, err := io.WriteString(conn, cmd+"\n"); err != nil {
		return fmt.Errorf("sending command to running instance: %w", err)
	}

	reply, err := readBoundedLine(conn, MaxCommandBytes)
	if err != nil {
		return fmt.Errorf("reading reply from running instance: %w", err)
	}

	if reply != replyOK {
		return fmt.Errorf("running instance rejected %q: %q", cmd, reply)
	}

	return nil
}

func readBoundedLine(r io.Reader, limit int64) (string, error) {
	br := bufio.NewReaderSize(io.LimitReader(r, limit+1), int(limit+1))

	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}

	if int64(len(line)) > limit {
		return "", fmt.Errorf("command exceeds %d bytes", limit)
	}

	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return "", errors.New("empty command")
	}

	return trimmed, nil
}

func resolvePaths(dir, key string) (lockPath, sockPath string, err error) {
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", "", fmt.Errorf("creating instance directory: %w", err)
	}

	base := baseName(key)
	lockPath = filepath.Join(dir, base+".lock")
	sockPath = filepath.Join(dir, base+".sock")

	if len(sockPath) <= maxSunPathBytes {
		return lockPath, sockPath, nil
	}

	// Keep the socket under macOS's 104-byte sockaddr_un.sun_path limit by
	// placing it in a verified user-private /tmp directory keyed on (dir, key).
	shortDir, err := ensureShortSocketDir()
	if err != nil {
		return "", "", err
	}

	sum := sha256.Sum256([]byte(filepath.Clean(dir) + "\x00" + key))
	shortName := "r-" + hex.EncodeToString(sum[:8]) + ".sock"

	return lockPath, filepath.Join(shortDir, shortName), nil
}

func baseName(key string) string {
	if key == "" || key == "default" {
		return "run"
	}

	sum := sha256.Sum256([]byte(key))

	return "run-" + hex.EncodeToString(sum[:6])
}

func ensureShortSocketDir() (string, error) {
	uid := os.Getuid()
	dir := filepath.Join("/tmp", "bqui-"+strconv.Itoa(uid))

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating short socket directory: %w", err)
	}

	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}

	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("short socket directory %s is not a real directory", dir)
	}

	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != uid {
		return "", fmt.Errorf("short socket directory %s is not owned by uid %d", dir, uid)
	}

	if info.Mode().Perm()&0o077 != 0 {
		//nolint:gosec // G302: user-private socket directory requires owner execute bit (0700).
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", fmt.Errorf("securing short socket directory: %w", err)
		}
	}

	return dir, nil
}
