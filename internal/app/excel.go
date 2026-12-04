package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/fsbound"
)

// Open in Excel writes each workbook to bqui's own folder and keeps the
// newest ExcelKeep of them: opening one more deletes the oldest.
const (
	ExcelKeep = 20
	// excelListMax bounds the folder listing; a folder holding more
	// entries is pruned among the ones listed.
	excelListMax = 1000
	// excelStalePartial is the age past which an unfinished workbook is
	// left from a crash, not an export still running.
	excelStalePartial = 24 * time.Hour
	// excelNameMax bounds the name taken from the job ID, in bytes.
	excelNameMax = 100
)

// ExcelFile returns where an Open in Excel workbook named after name
// goes in dir: "<name>.xlsx", or "<name> formatted.xlsx", numbered
// ("<name> 2.xlsx") when taken, because Excel cannot open two workbooks
// of the same file name at once. It creates dir, deletes the oldest
// workbooks so the new one makes ExcelKeep, and deletes unfinished ones
// older than a day.
func ExcelFile(dir, name string, formatted bool) (string, error) {
	if dir == "" {
		return "", errors.New("app: no folder for Excel workbooks")
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("app: excel folder: %w", err)
	}

	if err := pruneExcel(dir, ExcelKeep-1); err != nil {
		return "", err
	}

	base := excelName(name)
	if formatted {
		base += " formatted"
	}

	for n := 1; n <= excelListMax; n++ {
		file := base
		if n > 1 {
			file += " " + strconv.Itoa(n)
		}

		path := filepath.Join(dir, file+".xlsx")
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			return path, nil
		}
	}

	return "", fmt.Errorf("app: %d workbooks named %q already in %s", excelListMax, base, dir)
}

// excelName makes a job ID a file name: no path separators, colons or
// leading dots, at most excelNameMax bytes, "results" when empty.
func excelName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r < 0x20 {
			return '_'
		}

		return r
	}, name)

	for len(name) > excelNameMax {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}

	name = strings.TrimLeft(name, ".")
	if strings.TrimSpace(name) == "" {
		return "results"
	}

	return name
}

// pruneExcel keeps the newest keep workbooks in dir and deletes older
// ones, and deletes unfinished workbooks older than excelStalePartial.
// Other files are left alone.
func pruneExcel(dir string, keep int) error {
	entries, _, err := fsbound.ReadDir(dir, excelListMax)
	if err != nil {
		return fmt.Errorf("app: excel folder: %w", err)
	}

	type workbook struct {
		path string
		mod  time.Time
	}

	var books []workbook

	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}

		info, err := e.Info()
		if err != nil {
			continue // gone meanwhile
		}

		path := filepath.Join(dir, e.Name())

		switch {
		case isExcelPartial(e.Name()):
			if time.Since(info.ModTime()) > excelStalePartial {
				_ = os.Remove(path)
			}
		case strings.HasSuffix(e.Name(), ".xlsx"):
			books = append(books, workbook{path, info.ModTime()})
		}
	}

	if len(books) <= keep {
		return nil
	}

	slices.SortFunc(books, func(a, b workbook) int { return b.mod.Compare(a.mod) }) // newest first

	for _, b := range books[max(keep, 0):] {
		if err := os.Remove(b.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("app: excel folder: %w", err)
		}
	}

	return nil
}

func isExcelPartial(name string) bool {
	if !strings.HasSuffix(name, partialSuffix) {
		return false
	}

	stem := strings.TrimSuffix(name, partialSuffix)
	if strings.HasSuffix(stem, ".xlsx") {
		return true
	}

	return strings.HasPrefix(stem, ".") && strings.Contains(stem, ".xlsx.")
}
