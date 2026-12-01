// Package errors provides domain-specific error wrapping and classification
// for flowspace. It standardizes error handling across store, objectstore,
// session, and server layers.
package errors

import (
	"errors"
	"fmt"
)

// Sentinel errors matching the store/objectstore layer.
var (
	ErrNotFound    = errors.New("not found")
	ErrConflict    = errors.New("conflict")
	ErrInvalid     = errors.New("invalid")
	ErrUnavailable = errors.New("unavailable")
)

// Wrapf wraps an error with a formatted message, preserving the original
// for errors.Is / errors.As classification.
func Wrapf(err error, format string, args ...interface{}) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf(format+": %w", append(args, err)...)
}

// IsNotFound reports whether err (or any error in its chain) is a not-found
// error from the store or objectstore layer.
func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}

// IsConflict reports whether err is a conflict (e.g. busy session).
func IsConflict(err error) bool {
	return errors.Is(err, ErrConflict)
}

// IsInvalid reports whether err is a validation/invalid-path error.
func IsInvalid(err error) bool {
	return errors.Is(err, ErrInvalid)
}

// IsUnavailable reports whether err is a dependency/service-unavailable error.
func IsUnavailable(err error) bool {
	return errors.Is(err, ErrUnavailable)
}
