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
	field := func(name string) (uint64, bool) {
		x := v.FieldByName(name)
		if !x.IsValid() {
			return 0, false
		}
		switch x.Kind() {
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			return x.Uint(), true
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if x.Int() < 0 {
				return 0, false
			}
			return uint64(x.Int()), true
		default:
			return 0, false
		}
	}
	dev, ok := field("Dev")
	if !ok {
		return nil
	}
	ino, ok := field("Ino")
	if !ok {
		return nil
	}
	return &SocketIdentity{Dev: dev, Ino: ino}
}
