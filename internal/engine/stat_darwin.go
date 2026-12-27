package engine

import "syscall"

const ufCompressed = 0x20

func isCompressed(st *syscall.Stat_t) bool { return st.Flags&ufCompressed != 0 }
func ctimeOf(st *syscall.Stat_t) int64     { return st.Ctimespec.Nano() }
