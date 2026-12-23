// Package dextest writes minimal dex files for tests: class definitions without members.
// The "code" of a class is stored as its source file name.
package dextest

import (
	"encoding/binary"
	"sort"
)

// Build makes a dex with the given classes (signature → code).
func Build(classes map[string]string) []byte {
	var sigs []string
	for s := range classes {
		sigs = append(sigs, s)
	}
	sort.Strings(sigs)
	n := uint32(len(sigs))
	const head = 0x70
	stringIDs := uint32(head)
	typeIDs := stringIDs + 2*n*4
	defs := typeIDs + n*4
	data := defs + n*32
	b := make([]byte, data)
	copy(b, "dex\n035\x00")
	put := func(off, v uint32) { binary.LittleEndian.PutUint32(b[off:], v) }
	put(0x38, 2*n)
	put(0x3c, stringIDs)
	put(0x40, n)
	put(0x44, typeIDs)
	put(0x60, n)
	put(0x64, defs)
	for i, s := range sigs {
		i := uint32(i)
		for k, v := range []string{s, classes[s]} {
			put(stringIDs+(2*i+uint32(k))*4, uint32(len(b)))
			b = binary.AppendUvarint(b, uint64(len(v)))
			b = append(append(b, v...), 0)
		}
		put(typeIDs+i*4, 2*i)
		put(defs+i*32, i)
		put(defs+i*32+16, 2*i+1)
	}
	put(0x20, uint32(len(b)))
	return b
}

// Parse is the inverse of Build.
func Parse(b []byte) map[string]string {
	u32 := func(off uint32) uint32 { return binary.LittleEndian.Uint32(b[off:]) }
	str := func(i uint32) string {
		off := u32(u32(0x3c) + i*4)
		n, w := binary.Uvarint(b[off:])
		return string(b[int(off)+w : int(off)+w+int(n)])
	}
	out := map[string]string{}
	for i := uint32(0); i < u32(0x60); i++ {
		def := u32(0x64) + i*32
		out[str(u32(u32(0x44)+u32(def)*4))] = str(u32(def + 16))
	}
	return out
}
