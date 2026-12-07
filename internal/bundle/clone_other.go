//go:build !darwin

package bundle

import "errors"

func cloneFile(_, _ string) error {
	return errors.ErrUnsupported
}

func registerBundle(string) {}
