package main

import "unsafe"

func unsafePtrString(p *uint16) unsafe.Pointer {
	return unsafe.Pointer(p)
}

func unsafePtrInt64(p *int64) unsafe.Pointer {
	return unsafe.Pointer(p)
}
