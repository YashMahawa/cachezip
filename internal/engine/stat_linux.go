package engine

import "syscall"

func isCompressed(*syscall.Stat_t) bool { return false } // not visible through stat on Linux
func ctimeOf(st *syscall.Stat_t) int64  { return st.Ctim.Nano() }
