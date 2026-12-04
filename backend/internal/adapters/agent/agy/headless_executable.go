package agy

import (
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrHeadlessExecutableUnavailable means a host-pinned executable is no longer
// the usable file that was verified when the MCP helper started.
var ErrHeadlessExecutableUnavailable = errors.New("the pinned Antigravity CLI executable is unavailable or has changed")

// HeadlessExecutable binds a local host's executable choice for the lifetime
// of one helper. It is deliberately not configurable by an MCP request.
type HeadlessExecutable struct {
	path string
	info os.FileInfo
}

// PinHeadlessExecutable accepts the canonical native executable path supplied
// by the trusted host. It does not discover executables or attest vendor
// provenance; hosts must select an executable from their trusted installation.
func PinHeadlessExecutable(path string) (*HeadlessExecutable, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return nil, errors.New("expected a canonical absolute path")
	}
	base := filepath.Base(path)
	if runtime.GOOS == "windows" {
		base = strings.ToLower(base)
		if base != "agy.exe" && base != "antigravity.exe" {
			return nil, errors.New("expected a native agy.exe or antigravity.exe, not a command script")
		}
	} else if base != "agy" && base != "antigravity" {
		return nil, errors.New("expected a native agy or antigravity executable")
	}
	info, err := inspectHeadlessExecutable(path)
	if err != nil {
		return nil, err
	}
	return &HeadlessExecutable{path: path, info: info}, nil
}

func inspectHeadlessExecutable(path string) (os.FileInfo, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, errors.New("the Antigravity CLI executable does not exist or is inaccessible")
	}
	if resolved != path && !(runtime.GOOS == "windows" && strings.EqualFold(resolved, path)) {
		return nil, errors.New("expected a canonical executable path without symbolic links")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
		return nil, errors.New("the Antigravity CLI path is not a regular executable file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("the Antigravity CLI executable is inaccessible")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !isNativeHeadlessExecutable(file) {
		return nil, errors.New("the Antigravity CLI must be a native executable, not an interpreter script")
	}
	return opened, nil
}

func isNativeHeadlessExecutable(file *os.File) bool {
	switch runtime.GOOS {
	case "windows":
		binary, err := pe.NewFile(file)
		return err == nil && binary.OptionalHeader != nil &&
			binary.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE != 0 &&
			binary.Characteristics&pe.IMAGE_FILE_DLL == 0
	case "darwin":
		if fat, err := macho.NewFatFile(file); err == nil {
			for _, arch := range fat.Arches {
				if arch.File.Type != macho.TypeExec {
					return false
				}
			}
			return len(fat.Arches) > 0
		}
		binary, err := macho.NewFile(file)
		return err == nil && binary.Type == macho.TypeExec
	default:
		binary, err := elf.NewFile(file)
		return err == nil && binary.Entry != 0 && (binary.Type == elf.ET_EXEC || binary.Type == elf.ET_DYN)
	}
}

func (p *HeadlessExecutable) verifiedPath() (string, error) {
	if p.info == nil {
		return "", ErrHeadlessExecutableUnavailable
	}
	info, err := inspectHeadlessExecutable(p.path)
	if err != nil || !os.SameFile(p.info, info) ||
		p.info.Size() != info.Size() || !p.info.ModTime().Equal(info.ModTime()) {
		return "", ErrHeadlessExecutableUnavailable
	}
	return p.path, nil
}
