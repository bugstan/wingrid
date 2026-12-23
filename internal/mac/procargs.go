package mac

import (
	"bytes"
	"encoding/binary"
)

// ParseProcArgs returns the arguments from the result of sysctl KERN_PROCARGS2: the number of arguments, the path of the executable, zero
// bytes for alignment, the arguments and then the environment, which is not read.
func ParseProcArgs(b []byte) []string {
	if len(b) < 4 {
		return nil
	}
	n := int(int32(binary.LittleEndian.Uint32(b)))
	b = b[4:]
	i := bytes.IndexByte(b, 0)
	if i < 0 {
		return nil
	}
	b = bytes.TrimLeft(b[i:], "\x00")
	var out []string
	for len(out) < n {
		i := bytes.IndexByte(b, 0)
		if i < 0 {
			break
		}
		out = append(out, string(b[:i]))
		b = b[i+1:]
	}
	return out
}
