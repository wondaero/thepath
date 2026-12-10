// Thepath reads explicitly listed files with the current user's permissions.
package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf16"
)

type fileEntry struct {
	source string
	target string
}

func unquote(path string) string {
	if len(path) >= 2 && (path[0] == '"' || path[0] == '\'') && path[len(path)-1] == path[0] {
		return strings.TrimSpace(path[1 : len(path)-1])
	}
	return path
}

func absolutePath(line string) (string, error) {
	path := filepath.FromSlash(unquote(line))
	if !filepath.IsAbs(path) {
		return "", errors.New("절대 경로를 입력해 주세요")
	}
	volume := filepath.VolumeName(path)
	if volume != "" && (len(volume) != 2 || volume[1] != ':' || strings.Contains(path[len(volume):], ":")) {
		return "", errors.New("드라이브 문자로 시작하는 로컬 경로를 입력해 주세요")
	}
	return filepath.Clean(path), nil
}

// A relative folder hint identifies a contiguous sequence of ancestor names.
func trimFolderHint(target, hint string) (string, error) {
	folders := strings.Split(target, "/")
	wanted := strings.Split(hint, "/")
	for _, part := range wanted {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `:*?"<>|`) {
			return "", errors.New("폴더 이름 또는 전체 경로를 입력해 주세요")
		}
	}
	end := -1
	for start := 0; start+len(wanted) < len(folders); start++ {
		next := start + len(wanted)
		if !strings.EqualFold(strings.Join(folders[start:next], "/"), hint) {
			continue
		}
		if end != -1 {
			return "", errors.New("같은 폴더 경로가 여러 번 나와요. 전체 경로를 입력해 주세요")
		}
		end = next
	}
	if end == -1 {
		return "", fmt.Errorf("상위 경로에서 %q 폴더를 찾을 수 없어요", hint)
	}
	return strings.Join(folders[end:], "/"), nil
}

func zipPath(source, base string) (string, error) {
	if base != "" {
		if !strings.EqualFold(filepath.VolumeName(source), filepath.VolumeName(base)) {
			return "", fmt.Errorf("파일 드라이브 %s와 기준 드라이브 %s가 달라요", filepath.VolumeName(source), filepath.VolumeName(base))
		}
		relative, err := filepath.Rel(base, source)
		if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return "", errors.New("기준 폴더 아래의 파일을 입력해 주세요")
		}
		return filepath.ToSlash(relative), nil
	}
	return strings.TrimLeft(filepath.ToSlash(source[len(filepath.VolumeName(source)):]), "/"), nil
}

func checkFile(source string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("일반 파일을 입력해 주세요")
	}
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	return file.Close()
}

func addFile(archive *zip.Writer, entry fileEntry) error {
	file, err := os.Open(entry.source)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("일반 파일이 아닙니다")
	}
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	header.Name = entry.target
	header.Method = zip.Deflate
	destination, err := archive.CreateHeader(header)
	if err != nil {
		return err
	}
	_, err = io.Copy(destination, file)
	return err
}

func writeArchive(destination string, entries []fileEntry) (result error) {
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if result != nil {
			file.Close()
			if err := os.Remove(destination); err != nil {
				result = errors.Join(result, fmt.Errorf("미완성 ZIP 정리 실패: %w", err))
			}
		}
	}()
	archive := zip.NewWriter(file)
	for _, entry := range entries {
		if err := addFile(archive, entry); err != nil {
			return fmt.Errorf("%s: %w", entry.source, err)
		}
	}
	if err := archive.Close(); err != nil {
		return err
	}
	return file.Close()
}

type importResult struct {
	source     string
	err        error
	duplicates int
}

func importFile(line string) importResult {
	source, err := absolutePath(strings.TrimSpace(line))
	if err != nil {
		return importResult{source: line, err: err}
	}
	return importResult{source: source, err: checkFile(source)}
}

func importPath(line string) []importResult {
	source, err := absolutePath(strings.TrimSpace(line))
	if err != nil {
		return []importResult{{source: line, err: err}}
	}
	info, err := os.Lstat(source)
	if err == nil && info.IsDir() {
		results := importFolder(source)
		if len(results) != 0 {
			return results
		}
		return []importResult{{source: source, err: errors.New("폴더에 가져올 파일이 없어요")}}
	}
	if err == nil {
		err = checkFile(source)
	}
	return []importResult{{source: source, err: err}}
}

func importFolder(root string) []importResult {
	var results []importResult
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			results = append(results, importResult{source: path, err: err})
		} else if !entry.IsDir() && entry.Type().IsRegular() {
			results = append(results, importFile(path))
		}
		return nil
	})
	return results
}

func preview(files []importResult, baseText string, flatten bool, separator string) ([]fileEntry, []string, bool) {
	if flatten && strings.ContainsFunc(separator, func(r rune) bool {
		return r < 32 || strings.ContainsRune(`<>:"/\|?*`, r)
	}) {
		return nil, []string{"대체 텍스트에 Windows 폴더명으로 사용할 수 없는 문자가 있어요."}, false
	}
	var entries []fileEntry
	var issues []string
	var base, hint string
	if text := unquote(strings.TrimSpace(baseText)); text != "" {
		path := filepath.FromSlash(text)
		if filepath.IsAbs(path) || filepath.VolumeName(path) != "" || strings.HasPrefix(text, "/") || strings.HasPrefix(text, `\`) {
			var err error
			base, err = absolutePath(path)
			if err != nil {
				return nil, []string{fmt.Sprintf("기준 경로 오류 | %v (%s). 기준 폴더 선택 버튼을 사용할 수 있어요.", err, text)}, false
			}
		} else {
			hint = strings.TrimRight(strings.ReplaceAll(text, `\`, "/"), "/")
		}
	}
	occupied := make(map[string]bool)
	folders := make(map[string]bool)
	blocked := false
	for _, file := range files {
		if file.duplicates > 0 {
			issues = append(issues, fmt.Sprintf("중복 입력 %d건 | %s", file.duplicates, file.source))
		}
		if file.err != nil {
			issues = append(issues, fmt.Sprintf("읽기 실패 | %s (%v)", file.source, file.err))
			continue
		}
		target, err := zipPath(file.source, base)
		if err == nil && hint != "" {
			target, err = trimFolderHint(target, hint)
		}
		if err != nil {
			issues = append(issues, fmt.Sprintf("경로 오류 | %s (%v)", file.source, err))
			continue
		}
		if flatten {
			if cut := strings.LastIndexByte(target, '/'); cut >= 0 {
				parent := strings.ReplaceAll(target[:cut], "/", separator)
				if !filepath.IsLocal(parent) || strings.HasSuffix(parent, ".") || strings.HasSuffix(parent, " ") {
					issues = append(issues, fmt.Sprintf("Windows 폴더명으로 사용할 수 없어요 | %s", parent))
					blocked = true
					continue
				}
				if len(utf16.Encode([]rune(parent))) > 255 {
					issues = append(issues, fmt.Sprintf("폴더 이름이 너무 길어요 | %s. 상위 경로를 더 빼거나 경로 유지 방식을 선택해 주세요.", target))
					blocked = true
					continue
				}
				target = parent + target[cut:]
			}
		}
		key := strings.ToLower(target)
		parts := strings.Split(key, "/")
		conflict := occupied[key] || folders[key]
		for depth := 1; depth < len(parts); depth++ {
			conflict = conflict || occupied[strings.Join(parts[:depth], "/")]
		}
		if conflict {
			blocked = true
			issues = append(issues, fmt.Sprintf("ZIP 경로 충돌 | %s → %s. 폴더 구성이나 제외 경로를 바꿔 주세요.", file.source, target))
			continue
		}
		for depth := 1; depth < len(parts); depth++ {
			folders[strings.Join(parts[:depth], "/")] = true
		}
		occupied[key] = true
		entries = append(entries, fileEntry{file.source, target})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].target < entries[j].target
	})
	return entries, issues, !blocked
}

func renderTree(entries []fileEntry) []string {
	var lines []string
	var last []string
	for _, entry := range entries {
		parts := strings.Split(entry.target, "/")
		dirs := parts[:len(parts)-1]
		shared := 0
		for shared < len(dirs) && shared < len(last) && dirs[shared] == last[shared] {
			shared++
		}
		for i := shared; i < len(dirs); i++ {
			lines = append(lines, strings.Repeat("    ", i)+dirs[i]+"/")
		}
		lines = append(lines, strings.Repeat("    ", len(dirs))+parts[len(parts)-1])
		last = dirs
	}
	return lines
}
