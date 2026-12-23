//go:build darwin && !cgo

package watch

// Without cgo, macOS watching falls back to kqueue, which needs an open
// file per watched file: not usable for large trees. Listing is used then.
const supported = false
