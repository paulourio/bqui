package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/paulourio/bqui/internal/bq"
)

const (
	// DefaultStorageStartTimeout bounds opening a Storage Read session and
	// receiving its first batch, matching netbound.DefaultConnectLimit.
	// Without it, apiv1's CreateReadSession retries for 10 minutes and
	// ReadRows retries Unavailable indefinitely when gRPC cannot reach
	// BigQuery (for example behind a corporate proxy).
	DefaultStorageStartTimeout = 15 * time.Second
	// DefaultStorageCooldown is how long Runner skips Storage Read after a
	// connectivity or startup failure, falling back directly to REST instead
	// of paying the startup timeout on every subsequent run.
	DefaultStorageCooldown = 5 * time.Minute
)

// ErrStorageTimeout means a Storage Read session did not open or deliver its
// first batch within StorageStartTimeout.
var ErrStorageTimeout = errors.New("app: Storage Read session timed out")

func (rn *Runner) storageStartTimeout() time.Duration {
	if rn.opts.StorageStartTimeout > 0 {
		return rn.opts.StorageStartTimeout
	}

	return DefaultStorageStartTimeout
}

func (rn *Runner) storageCooldown() time.Duration {
	if rn.opts.StorageCooldown > 0 {
		return rn.opts.StorageCooldown
	}

	return DefaultStorageCooldown
}

// storageCoolingDown reports whether a recent connectivity or startup failure
// put Storage Read into cool-down.
func (rn *Runner) storageCoolingDown() bool {
	until := rn.storageDownUntil.Load()

	return until > 0 && time.Now().UnixNano() < until
}

// openStorage opens a Storage Read session bounded by StorageStartTimeout.
func (rn *Runner) openStorage(ctx context.Context, opener StorageOpener, ref bq.TableRef) (StorageSession, error) {
	openCtx, cancel := context.WithTimeout(ctx, rn.storageStartTimeout())
	defer cancel()

	sess, err := opener(openCtx, ref)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		if openCtx.Err() != nil {
			return nil, fmt.Errorf("%w: %w", ErrStorageTimeout, err)
		}

		return nil, err
	}

	return sess, nil
}

// grpcStatusCode returns the gRPC status code of err, unwrapping fmt.Errorf
// chains (status.Code alone misses wrapped errors).
func grpcStatusCode(err error) (codes.Code, bool) {
	var se interface{ GRPCStatus() *status.Status }
	if errors.As(err, &se) {
		if st := se.GRPCStatus(); st != nil {
			return st.Code(), true
		}
	}

	return codes.OK, false
}

// storageFallback classifies a Storage Read startup error: fallback says
// whether REST (tabledata.list or getQueryResults) should be tried instead,
// and cooldown whether the failure looks environment-wide (stalled or
// unavailable gRPC, or missing readsessions.create permission) so subsequent
// runs skip Storage Read for StorageCooldown.
func storageFallback(err error) (fallback, cooldown bool) {
	if err == nil {
		return false, false
	}

	if errors.Is(err, ErrStorageTimeout) || errors.Is(err, context.DeadlineExceeded) {
		return true, true
	}

	if code, ok := grpcStatusCode(err); ok {
		switch code {
		case codes.DeadlineExceeded, codes.Unavailable, codes.Unimplemented:
			return true, true
		default:
		}
	}

	if strings.Contains(err.Error(), "bigquery.readsessions.create") {
		return true, true
	}

	if _, _, needsFilter := requiredPartitionFilter(err); needsFilter {
		return true, false
	}

	return false, false
}

// noteStorageFailure records a Storage Read failure that can fall back to
// REST, activating the cool-down when appropriate, and returns true if the
// caller should fall back.
func (rn *Runner) noteStorageFailure(err error, ref bq.TableRef) bool {
	fallback, cooldown := storageFallback(err)
	if !fallback {
		return false
	}

	if cooldown {
		raise(&rn.storageDownUntil, time.Now().Add(rn.storageCooldown()).UnixNano())
	}

	rn.log.Warn("Storage Read unavailable; falling back to REST",
		slog.String("table", ref.String()), slog.Bool("cooldown", cooldown), slog.Any("error", err))

	return true
}
