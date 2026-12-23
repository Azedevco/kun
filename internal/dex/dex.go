// Package dex lists the classes defined in a DEX file.
package dex

import (
	"encoding/binary"
	"errors"
	"fmt"
)

var errShort = errors.New("truncated dex file")

// Classes returns the type descriptors ("Lcom/x/Foo;") of the classes defined in b.
func Classes(b []byte) ([]string, error) {
	if len(b) < 0x70 || string(b[:4]) != "dex\n" {
		return nil, errors.New("not a dex file")
	}
	u32 := func(off uint32) (uint32, error) {
		if uint64(off)+4 > uint64(len(b)) {
			return 0, errShort
		}
		return binary.LittleEndian.Uint32(b[off:]), nil
	}
	head := func(off uint32) uint32 { v, _ := u32(off); return v }
	stringIDs, typeIDs := head(0x3c), head(0x44)
	n, defs := head(0x60), head(0x64)
	if uint64(defs)+uint64(n)*32 > uint64(len(b)) {
		return nil, errShort
	}
	out := make([]string, 0, n)
	for i := uint32(0); i < n; i++ {
		typ, err := u32(defs + i*32)
		if err != nil {
			return nil, err
		}
		str, err := u32(typeIDs + typ*4)
		if err != nil {
			return nil, err
		}
		off, err := u32(stringIDs + str*4)
		if err != nil {
			return nil, err
		}
		s, err := str8(b, off)
		if err != nil {
			return nil, fmt.Errorf("class %d: %w", i, err)
		}
		out = append(out, s)
	}
	return out, nil
}

// str8 reads a string_data_item: ULEB128 length, then NUL-terminated modified UTF-8.
func str8(b []byte, off uint32) (string, error) {
	i := uint64(off)
	for {
		if i >= uint64(len(b)) {
			return "", errShort
		}
		i++
		if b[i-1] < 0x80 {
			break
		}
	}
	for e := i; e < uint64(len(b)); e++ {
		if b[e] == 0 {
			return string(b[i:e]), nil
		}
	}
	return "", errShort
}
