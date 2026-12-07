//go:build windows

package evidence

// Windows does not support os.File.Sync on a directory handle. The body has
// already been flushed and renamed before this point; attempting a directory
// flush would report access denied after a successful evidence write.
func syncEvidenceDirectory(string) error { return nil }
