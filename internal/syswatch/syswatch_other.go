//go:build !windows && !(darwin && cgo)

package syswatch

import (
	"context"
	"errors"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Watch works only on Windows; other platforms are only for testing the pure logic.
func Watch(ctx context.Context) (<-chan Event, *Status, error) {
	return nil, nil, errors.New(i18n.T("syswatch.Watch runs only on Windows", "syswatch.Watch 只能在 Windows 上运行"))
}

// KeepDisplayOn does nothing on platforms other than Windows.
func KeepDisplayOn(on bool) error { return nil }
