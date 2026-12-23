package state

import (
	"errors"

	"github.com/bugstan/wingrid/internal/i18n"
)

// CleanupConfig is the automatic cleanup setting of Windows; the zero value keeps old state files valid.
type CleanupConfig struct {
	Mode    string `json:"mode"`
	Minutes int    `json:"minutes"`
}

func (c CleanupConfig) Effective() CleanupConfig {
	if c.Mode == "" {
		c.Mode = "blank"
	}
	if c.Minutes == 0 {
		c.Minutes = 30
	}
	return c
}

func (c CleanupConfig) Validate() error {
	if c.Mode != "blank" && c.Mode != "idle" {
		return errors.New(i18n.T("cleanup mode must be blank or idle", "清理范围须为 blank 或 idle"))
	}
	if c.Minutes != 30 && c.Minutes != 60 && c.Minutes != 120 {
		return errors.New(i18n.T("cleanup time must be 30, 60 or 120 minutes", "清理时长须为 30、60 或 120 分钟"))
	}
	return nil
}
