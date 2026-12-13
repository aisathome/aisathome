//go:build !unix

// SPDX-License-Identifier: Apache-2.0
package atomicfile

import "os"

func umask() os.FileMode { return 0 }
