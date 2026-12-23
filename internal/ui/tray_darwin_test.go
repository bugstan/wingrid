//go:build cgo

package ui

import (
	"reflect"
	"testing"

	"github.com/bugstan/wingrid/internal/mac"
)

func TestFlattenMenu(t *testing.T) {
	got := flattenMenu([]MenuItem{
		{Label: "Slot 1 a && b 9533", Sub: []MenuItem{{Label: "info", Disabled: true}, {Separator: true}, {ID: 1, Label: "Close"}}},
		{Separator: true},
		{ID: 2, Label: "Quit", Checked: true},
	}, 0, nil)
	want := []mac.MenuItem{
		{Label: "Slot 1 a & b 9533", Enabled: true}, {Depth: 1, Label: "info"}, {Depth: 1}, {Depth: 1, ID: 1, Label: "Close", Enabled: true},
		{}, {ID: 2, Label: "Quit", Checked: true, Enabled: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}
