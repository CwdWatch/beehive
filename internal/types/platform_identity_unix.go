//go:build !windows

package types

import (
	"os"
	"reflect"
)

func socketIdentityAt(path string) *SocketIdentity {
	fi, e := os.Lstat(path)
	if e != nil || fi.Sys() == nil {
		return nil
	}
	v := reflect.Indirect(reflect.ValueOf(fi.Sys()))
	dev, ino := v.FieldByName("Dev"), v.FieldByName("Ino")
	if !dev.IsValid() || !ino.IsValid() || dev.Kind() != reflect.Uint64 || ino.Kind() != reflect.Uint64 {
		return nil
	}
	return &SocketIdentity{Dev: dev.Uint(), Ino: ino.Uint()}
}
