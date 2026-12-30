//go:build !linux

package similarity

import "context"

func IsolationInstalled() bool { return false }

func sandbox(context.Context, job) ([]byte, []byte, error) {
	return nil, nil, ErrIsolation
}
