package serialport

import "io"

type Port interface {
	io.ReadWriteCloser
	SetMode(baud int, flow bool) error
	SetControlLines(dtr, rts bool) error
	Flush() error
}

type Info struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	FriendlyName string `json:"friendly_name,omitempty"`
	VID          string `json:"vid,omitempty"`
	PID          string `json:"pid,omitempty"`
	Kind         string `json:"kind,omitempty"`
	Recommended  bool   `json:"recommended,omitempty"`
}
