//go:build !linux

package api

import "errors"

// diskStats is only implemented on Linux; the service is deployed on Linux,
// but keeping a stub lets the backend compile and test on Windows/macOS.
func diskStats(string) (total, free int64, err error) {
	return 0, 0, errors.New("disk statistics are not supported on this platform")
}
