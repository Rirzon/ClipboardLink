package main

import (
	"encoding/binary"
	"testing"
	"unsafe"
)

func TestWindowsStructures(t *testing.T) {
	if unsafe.Sizeof(formatEtc{}) != 32 || unsafe.Sizeof(medium{}) != 24 || unsafe.Sizeof(drawItem{}) != 64 {
		t.Fatal("Unexpected x64 structure layout")
	}
	b := descriptor([]FileInfo{{Name: "test.bin", Size: int64(1) << 40}, {Name: "empty.txt", Size: 0}})
	if len(b) != 1188 || binary.LittleEndian.Uint32(b) != 2 || binary.LittleEndian.Uint32(b[68:]) != 256 || binary.LittleEndian.Uint32(b[72:]) != 0 || binary.LittleEndian.Uint16(b[76:]) != 't' {
		t.Fatal("Invalid FILEGROUPDESCRIPTORW")
	}
}

func TestTrayStructures(t *testing.T) {
	if unsafe.Sizeof(highContrast{}) != 16 || unsafe.Sizeof(monitorInfo{}) != 40 || unsafe.Sizeof(paintStruct{}) != 72 {
		t.Fatal("Unexpected x64 tray structure layout")
	}
}
