//go:build unix

// Package instance coordinates single-instance launches using an advisory
// file lock and a user-private Unix domain socket. Options.Key scopes the
// coordination; bqui uses one key for the whole app ("app", in cmd/bqui),
// so every library shares one running instance.
//
// The first launch acquires the flock and binds the socket; later launches
// with the same key connect, forward their commands (a new window, or paths
// to open), and exit without initializing AppKit or opening the local
// database.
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
	// CommandPing reaches the running instance and asks it for nothing: a
	// launch whose every path it refused still learns whether one runs.
	CommandPing = "ping"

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
	if cmd == CommandNewWindow || cmd == CommandPing {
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
	// defaults to CommandNewWindow (ignored when Commands is non-empty).
	Command string
	// Commands are sent in order over a single IPC connection when forwarding
	// to an already-running primary. When empty, Command is used (or
	// CommandNewWindow if both are empty).
	Commands []string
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

	mu        sync.Mutex
	serving   bool
	closed    bool
	closing   chan struct{}
	conns     map[net.Conn]struct{}
	closeOnce sync.Once
	closeErr  error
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

	var cmds []string
	switch {
	case len(opts.Commands) > 0:
		cmds = opts.Commands
	case opts.Command != "":
		cmds = []string{opts.Command}
	default:
		cmds = []string{CommandNewWindow}
	}

	for _, cmd := range cmds {
		if !isValidCommand(cmd) || len(cmd)+1 > MaxCommandBytes {
			return nil, false, errors.New("invalid instance command")
		}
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

		sendErr := sendCommands(sockPath, cmds, opts.DialTimeout, opts.IOTimeout)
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

	i.mu.Lock()
	if i.closed || i.serving {
		i.mu.Unlock()

		return
	}

	i.serving = true
	sem := make(chan struct{}, maxConcurrentConns)

	i.wg.Go(func() {
		i.acceptLoop(sem, onCommand)
	})
	i.mu.Unlock()
}

func (i *Instance) acceptLoop(sem chan struct{}, onCommand func(cmd string) error) {
	for {
		conn, err := i.listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}

			select {
			case <-i.closing:
				return
			default:
				continue
			}
		}

		if !i.trackConn(conn) {
			_ = conn.Close()

			return
		}

		select {
		case sem <- struct{}{}:
		case <-i.closing:
			i.untrackConn(conn)
			_ = conn.Close()

			return
		}

		i.mu.Lock()
		if i.closed {
			i.mu.Unlock()
			<-sem
			i.untrackConn(conn)
			_ = conn.Close()

			return
		}

		i.wg.Go(func() {
			defer func() {
				<-sem
				i.untrackConn(conn)
			}()

			i.handleConn(conn, onCommand)
		})
		i.mu.Unlock()
	}
}

func (i *Instance) trackConn(conn net.Conn) bool {
	i.mu.Lock()
	defer i.mu.Unlock()

	if i.closed {
		return false
	}

	if i.conns == nil {
		i.conns = make(map[net.Conn]struct{})
	}

	i.conns[conn] = struct{}{}

	return true
}

func (i *Instance) untrackConn(conn net.Conn) {
	i.mu.Lock()
	delete(i.conns, conn)
	i.mu.Unlock()
}

func (i *Instance) handleConn(conn net.Conn, onCommand func(cmd string) error) {
	defer func() { _ = conn.Close() }()

	br := bufio.NewReaderSize(conn, MaxCommandBytes+1)

	for {
		_ = conn.SetDeadline(time.Now().Add(i.ioTimeout))

		line, err := readBoundedLineFrom(br, MaxCommandBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}

			_, _ = io.WriteString(conn, replyErr+"\n")

			return
		}

		if !isValidCommand(line) || onCommand == nil {
			_, _ = io.WriteString(conn, replyErr+"\n")

			return
		}

		if line == CommandPing {
			if _, err := io.WriteString(conn, replyOK+"\n"); err != nil {
				return
			}

			continue
		}

		if err := onCommand(line); err != nil {
			_, _ = io.WriteString(conn, replyErr+"\n")

			return
		}

		if _, err := io.WriteString(conn, replyOK+"\n"); err != nil {
			return
		}
	}
}

// Close stops accepting connections, removes the socket file, and releases the
// advisory lock. Safe to call more than once or on a nil receiver.
func (i *Instance) Close() error {
	if i == nil {
		return nil
	}

	stopErr := i.stopAccepting()

	i.wg.Wait()

	i.closeOnce.Do(func() {
		i.closeErr = i.cleanupResources(stopErr)
	})

	return i.closeErr
}

func (i *Instance) stopAccepting() error {
	i.mu.Lock()
	defer i.mu.Unlock()

	if i.closed {
		return nil
	}

	i.closed = true
	if i.closing != nil {
		close(i.closing)
	}

	var stopErr error
	if i.listener != nil {
		if err := i.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			stopErr = err
		}
	}

	for conn := range i.conns {
		_ = conn.Close()
	}

	return stopErr
}

func (i *Instance) cleanupResources(stopErr error) error {
	closeErr := stopErr

	if i.sockPath != "" {
		if err := os.Remove(i.sockPath); err != nil && !errors.Is(err, os.ErrNotExist) && closeErr == nil {
			closeErr = err
		}
	}

	if i.lockFile != nil {
		_ = unix.Flock(int(i.lockFile.Fd()), unix.LOCK_UN)
		if err := i.lockFile.Close(); err != nil && closeErr == nil {
			closeErr = err
		}
	}

	return closeErr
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
		closing:   make(chan struct{}),
		conns:     make(map[net.Conn]struct{}),
	}, true, nil
}

func dialSocket(sockPath string, dialTimeout time.Duration) (net.Conn, error) {
	deadline := time.Now().Add(dialTimeout)
	var dialer net.Dialer
	var lastErr error

	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			if lastErr == nil {
				lastErr = errors.New("timed out connecting to running instance")
			}

			return nil, lastErr
		}

		ctx, cancel := context.WithTimeout(context.Background(), rem)
		c, err := dialer.DialContext(ctx, "unix", sockPath)
		cancel()

		if err == nil {
			return c, nil
		}

		lastErr = err
		time.Sleep(min(dialRetryInterval, rem))
	}
}

func sendCommands(sockPath string, cmds []string, dialTimeout, ioTimeout time.Duration) error {
	conn, err := dialSocket(sockPath, dialTimeout)
	if err != nil {
		return err
	}

	var payload strings.Builder
	for _, cmd := range cmds {
		payload.WriteString(cmd)
		payload.WriteByte('\n')
	}

	var writeMu sync.Mutex
	var writeErr error
	var wg sync.WaitGroup
	defer wg.Wait()
	defer func() { _ = conn.Close() }()

	wg.Go(func() {
		_, err := io.WriteString(conn, payload.String())
		if err == nil {
			if uc, ok := conn.(*net.UnixConn); ok {
				_ = uc.CloseWrite()
			}
		}

		writeMu.Lock()
		writeErr = err
		writeMu.Unlock()
	})

	br := bufio.NewReaderSize(conn, MaxCommandBytes+1)
	for _, cmd := range cmds {
		_ = conn.SetReadDeadline(time.Now().Add(ioTimeout))

		reply, err := readBoundedLineFrom(br, MaxCommandBytes)
		if err != nil {
			writeMu.Lock()
			werr := writeErr
			writeMu.Unlock()
			if werr != nil {
				return fmt.Errorf("sending command to running instance: %w", werr)
			}

			return fmt.Errorf("reading reply from running instance: %w", err)
		}

		if reply != replyOK {
			return fmt.Errorf("running instance rejected %q: %q", cmd, reply)
		}
	}

	return nil
}

func readBoundedLine(r io.Reader, limit int64) (string, error) {
	return readBoundedLineFrom(bufio.NewReaderSize(r, int(limit+1)), limit)
}

func readBoundedLineFrom(br *bufio.Reader, limit int64) (string, error) {
	if limit <= 0 {
		return "", errors.New("invalid command limit")
	}

	frag, err := br.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", fmt.Errorf("command exceeds %d bytes", limit)
	}

	if err != nil {
		if errors.Is(err, io.EOF) {
			if len(frag) == 0 {
				return "", io.EOF
			}

			return "", io.ErrUnexpectedEOF
		}

		return "", err
	}

	if int64(len(frag)) > limit {
		return "", fmt.Errorf("command exceeds %d bytes", limit)
	}

	trimmed := strings.TrimRight(string(frag), "\r\n")
	if trimmed == "" {
		return "", errors.New("empty command")
	}

	return trimmed, nil
}

func resolvePaths(dir, key string) (lockPath, sockPath string, err error) {
	if err = privateDir(dir); err != nil {
		return "", "", err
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
	dir := filepath.Join("/tmp", "bqui-"+strconv.Itoa(os.Getuid()))

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating short socket directory: %w", err)
	}

	// The shared /tmp may hold a link another user planted: refuse links.
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}

	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("short socket directory %s is not a real directory", dir)
	}

	if err := requirePrivate("short socket directory", dir, info); err != nil {
		return "", err
	}

	return dir, nil
}

// privateDir creates dir 0700 when it is absent and checks it with
// requirePrivate. It follows a link: the default folder lies under
// ~/Library/Caches, which a user may link elsewhere, and a link to a
// private folder of the user's is fine.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating instance directory: %w", err)
	}

	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("instance directory: %w", err)
	}

	return requirePrivate("instance directory", dir, info)
}

// requirePrivate checks that info describes a directory owned by this
// user and removes group and other access from it when it has any. role
// names the folder in its errors.
func requirePrivate(role, dir string, info os.FileInfo) error {
	if !info.IsDir() {
		return fmt.Errorf("%s %s is not a directory", role, dir)
	}

	uid := os.Getuid()

	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != uid {
		return fmt.Errorf("%s %s is not owned by uid %d", role, dir, uid)
	}

	if info.Mode().Perm()&0o077 != 0 {
		//nolint:gosec // G302: a private folder needs the owner's execute bit (0700).
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("securing %s %s: %w", role, dir, err)
		}
	}

	return nil
}
