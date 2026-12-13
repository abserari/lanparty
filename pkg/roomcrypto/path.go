package roomcrypto

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var (
	ErrUnsafePath = errors.New("unsafe relative file path")
)

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {}, "CONIN$": {}, "CONOUT$": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

func isUnsafePathRune(r rune) bool {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
		return true
	}
	switch r {
	case '<', '>', '"', '|', '?', '*':
		return true
	case 0x061c, 0x200e, 0x200f: // Arabic Letter Mark, LRM, RLM
		return true
	}
	// Unicode BiDi overrides and isolates (Trojan Source / filename spoofing).
	if (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
		return true
	}
	return false
}

// ValidateRelativePath normalizes and validates a transfer manifest relative path.
// It rejects empty paths, invalid UTF-8, absolute paths, drive letters, ".." traversal segments,
// control/BiDi-override characters, and Windows reserved device names.
func ValidateRelativePath(raw string) (string, error) {
	if raw == "" || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return "", ErrUnsafePath
	}
	// Reject Windows drive letters or colon-containing ADS paths.
	if strings.ContainsRune(raw, ':') {
		return "", ErrUnsafePath
	}
	// Convert backslashes so both Windows and POSIX inputs are checked consistently.
	norm := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(norm, "/") {
		return "", ErrUnsafePath
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", ErrUnsafePath
		}
		if strings.HasSuffix(seg, " ") || strings.HasSuffix(seg, ".") {
			return "", ErrUnsafePath
		}
		for _, r := range seg {
			if isUnsafePathRune(r) {
				return "", ErrUnsafePath
			}
		}
		base := seg
		if dot := strings.IndexByte(base, '.'); dot >= 0 {
			base = base[:dot]
		}
		base = strings.TrimRight(base, " .")
		if _, reserved := windowsReservedNames[strings.ToUpper(base)]; reserved {
			return "", ErrUnsafePath
		}
	}
	cleaned := path.Clean(norm)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") {
		return "", ErrUnsafePath
	}
	return cleaned, nil
}

// SafeJoinPath validates relPath and joins it under baseDir, ensuring both the lexical
// path and any existing ancestor/target symlink resolution remain strictly inside baseDir.
func SafeJoinPath(baseDir, relPath string) (string, error) {
	cleanRel, err := ValidateRelativePath(relPath)
	if err != nil {
		return "", err
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(absBase, filepath.FromSlash(cleanRel))
	absJoined, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	relCheck, err := filepath.Rel(absBase, absJoined)
	if err != nil || relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", ErrUnsafePath
	}

	// Verify no existing path component or target file escapes absBase via symlink.
	evalBase := absBase
	if resolved, err := filepath.EvalSymlinks(absBase); err == nil {
		evalBase = resolved
	}
	cur := absJoined
	for {
		info, lerr := os.Lstat(cur)
		if lerr == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", ErrUnsafePath
			}
			resolved, rerr := filepath.EvalSymlinks(cur)
			if rerr != nil {
				return "", ErrUnsafePath
			}
			relEval, eerr := filepath.Rel(evalBase, resolved)
			if eerr != nil || relEval == "." || relEval == ".." || strings.HasPrefix(relEval, ".."+string(filepath.Separator)) {
				return "", ErrUnsafePath
			}
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur || parent == absBase {
			break
		}
		cur = parent
	}
	return absJoined, nil
}
