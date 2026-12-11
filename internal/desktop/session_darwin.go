package desktop

import "syscall"

func processSession(pid int) (int, error) { return syscall.Getsid(pid) }
