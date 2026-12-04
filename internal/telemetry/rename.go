package telemetry

import "os"

func RenameOnto(from, to string) error { return os.Rename(from, to) }
