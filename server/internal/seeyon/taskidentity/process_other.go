//go:build !darwin && !linux && !windows

package taskidentity

import "errors"

func readProcess(int) (process, error) {
	return process{}, errors.New("task identity: process inspection unsupported")
}
