//go:build unix

package history

import "syscall"

// oNoFollow makes opening the history path fail if it is a symlink.
const oNoFollow = syscall.O_NOFOLLOW
