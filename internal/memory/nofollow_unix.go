//go:build unix

package memory

import "syscall"

const noFollow = syscall.O_NOFOLLOW
