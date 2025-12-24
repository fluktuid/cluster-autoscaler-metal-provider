package retry

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// Config holds retry configuration.
type Config struct {
	// MaxRetries is the maximum number of retry attempts.
	MaxRetries int
	// InitialBackoff is the initial backoff duration.
	InitialBackoff time.Duration
	// MaxBackoff is the maximum backoff duration.
	MaxBackoff time.Duration
	// BackoffMultiplier is the multiplier for exponential backoff.
	BackoffMultiplier float64
}

// DefaultConfig returns a default retry configuration.
func DefaultConfig() Config {
	return Config{
		MaxRetries:        5,
		InitialBackoff:    100 * time.Millisecond,
		MaxBackoff:        10 * time.Second,
		BackoffMultiplier: 2.0,
	}
}

// IsRetryableError checks if an error is retryable (rate limit or transient).
func IsRetryableError(err error) bool {
	if err == nil {
		return false
	}

	errStr := err.Error()

	// Rate limiter errors
	if strings.Contains(errStr, "rate limiter") {
		return true
	}
	if strings.Contains(errStr, "throttling") {
		return true
	}
	if strings.Contains(errStr, "too many requests") {
		return true
	}

	// Transient network errors
	if strings.Contains(errStr, "connection refused") {
		return true
	}
	if strings.Contains(errStr, "connection reset") {
		return true
	}
	if strings.Contains(errStr, "i/o timeout") {
		return true
	}
	if strings.Contains(errStr, "temporary failure") {
		return true
	}

	// Server-side errors that might be transient
	if strings.Contains(errStr, "server is currently unable") {
		return true
	}
	if strings.Contains(errStr, "503") {
		return true
	}
	if strings.Contains(errStr, "504") {
		return true
	}

	return false
}

// WithRetry executes the given function with retry logic for retryable errors.
// It uses exponential backoff between retries.
func WithRetry[T any](ctx context.Context, cfg Config, operation string, fn func(ctx context.Context) (T, error)) (T, error) {
	var result T
	var lastErr error
	backoff := cfg.InitialBackoff

	for attempt := 0; attempt <= cfg.MaxRetries; attempt++ {
		// Check if context is already cancelled
		if ctx.Err() != nil {
			log.Debug().
				Str("operation", operation).
				Int("attempt", attempt).
				Err(ctx.Err()).
				Msg("context cancelled before retry attempt")
			return result, ctx.Err()
		}

		result, lastErr = fn(ctx)

		if lastErr == nil {
			if attempt > 0 {
				log.Debug().
					Str("operation", operation).
					Int("attempt", attempt).
					Msg("operation succeeded after retry")
			}
			return result, nil
		}

		// Check if error is retryable
		if !IsRetryableError(lastErr) {
			log.Debug().
				Str("operation", operation).
				Int("attempt", attempt).
				Err(lastErr).
				Msg("non-retryable error, giving up")
			return result, lastErr
		}

		// Don't retry if we've exhausted attempts
		if attempt >= cfg.MaxRetries {
			log.Warn().
				Str("operation", operation).
				Int("attempts", attempt+1).
				Err(lastErr).
				Msg("max retries exceeded")
			return result, lastErr
		}

		log.Debug().
			Str("operation", operation).
			Int("attempt", attempt).
			Dur("backoff", backoff).
			Err(lastErr).
			Msg("retryable error, waiting before retry")

		// Wait with backoff
		select {
		case <-ctx.Done():
			log.Debug().
				Str("operation", operation).
				Err(ctx.Err()).
				Msg("context cancelled during backoff")
			return result, ctx.Err()
		case <-time.After(backoff):
		}

		// Increase backoff for next attempt
		backoff = time.Duration(float64(backoff) * cfg.BackoffMultiplier)
		if backoff > cfg.MaxBackoff {
			backoff = cfg.MaxBackoff
		}
	}

	return result, lastErr
}

// WithRetryNoResult executes the given function with retry logic for retryable errors.
// This variant is for functions that don't return a result value.
func WithRetryNoResult(ctx context.Context, cfg Config, operation string, fn func(ctx context.Context) error) error {
	_, err := WithRetry(ctx, cfg, operation, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, fn(ctx)
	})
	return err
}

// Do executes the given function with default retry configuration.
func Do[T any](ctx context.Context, operation string, fn func(ctx context.Context) (T, error)) (T, error) {
	return WithRetry(ctx, DefaultConfig(), operation, fn)
}

// DoNoResult executes the given function with default retry configuration.
func DoNoResult(ctx context.Context, operation string, fn func(ctx context.Context) error) error {
	return WithRetryNoResult(ctx, DefaultConfig(), operation, fn)
}

// IsContextCanceled checks if an error is due to context cancellation.
func IsContextCanceled(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
