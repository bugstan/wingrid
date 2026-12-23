package winmgr

import "github.com/bugstan/wingrid/internal/geom"

// Occupant is a window occupying a slot.
type Occupant struct {
	HWND    string  `json:"hwnd"`
	PID     uint32  `json:"pid"`
	Process string  `json:"process"`
	Title   string  `json:"title"`
	Port    int     `json:"port,omitempty"`
	Ratio   float64 `json:"ratio"` // overlap area / slot area
}

// SlotStatus is a slot and the windows occupying it.
type SlotStatus struct {
	geom.Slot
	Free      bool       `json:"free"`
	Yielded   bool       `json:"yielded,omitempty"`
	Occupants []Occupant `json:"occupants,omitempty"`
}

// ChainEntry is one level of the parent process chain.
type ChainEntry struct {
	PID     uint32 `json:"pid"`
	Process string `json:"process,omitempty"`
	Alive   bool   `json:"alive"`
	Created int64  `json:"created,omitempty"` // FILETIME
}
