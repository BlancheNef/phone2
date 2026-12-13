package record

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func Report(event, format string, args ...any) {
	fmt.Printf("%s %s %s\n", time.Now().Format("15:04:05.000"), event, fmt.Sprintf(format, args...))
}

func SavePrivate(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}
