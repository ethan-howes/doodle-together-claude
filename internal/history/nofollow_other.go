//go:build !unix

package history

// oNoFollow is unavailable here; symlinked paths are followed.
const oNoFollow = 0
