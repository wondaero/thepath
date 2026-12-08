// Thepath reads explicitly listed files with the current user's permissions.
package main

import (
	"archive/zip"
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type fileEntry struct {
	source string
	target string
}

func readLine(input *bufio.Reader) (string, error) {
	line, err := input.ReadString('\n')
	return strings.TrimSpace(line), err
}

func unquote(path string) string {
	if len(path) >= 2 && (path[0] == '"' || path[0] == '\'') && path[len(path)-1] == path[0] {
		return strings.TrimSpace(path[1 : len(path)-1])
	}
	return path
}

func absolutePath(line string) (string, error) {
	path := unquote(line)
	if !filepath.IsAbs(path) {
		return "", errors.New("절대 경로를 입력해 주세요")
	}
	volume := filepath.VolumeName(path)
	if volume != "" && (len(volume) != 2 || volume[1] != ':' || strings.Contains(path[len(volume):], ":")) {
		return "", errors.New("드라이브 문자로 시작하는 로컬 경로를 입력해 주세요")
	}
	return filepath.Clean(path), nil
}

func zipPath(source, base string) (string, error) {
	if base != "" {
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

func run(input *bufio.Reader, output io.Writer) error {
	fmt.Fprintln(output, "thepath | Windows ZIP 생성기")
	fmt.Fprintln(output, "파일의 전체 경로를 한 줄에 하나씩 붙여넣고 마지막에 빈 줄에서 Enter를 누르세요.")
	var sources []string
	for {
		line, err := readLine(input)
		if line != "" {
			sources = append(sources, line)
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if line == "" || err != nil {
			break
		}
	}
	if len(sources) == 0 {
		return errors.New("입력된 파일 경로가 없어요")
	}

	var base string
	for {
		fmt.Fprint(output, "\nZIP 기준 폴더 (선택 사항, 건너뛰려면 Enter): ")
		line, err := readLine(input)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if line == "" {
			break
		}
		base, err = absolutePath(line)
		if err == nil {
			break
		}
		fmt.Fprintln(output, err)
	}

	var entries []fileEntry
	seen := make(map[string]string)
	folders := make(map[string]bool)
	fmt.Fprintln(output, "\n파일 확인 결과")
	for _, line := range sources {
		source, err := absolutePath(line)
		if err != nil {
			fmt.Fprintf(output, "  경로 오류 | %s (%v)\n", line, err)
			continue
		}
		target, err := zipPath(source, base)
		if err != nil {
			fmt.Fprintf(output, "  경로 오류 | %s (%v)\n", source, err)
			continue
		}
		if err := checkFile(source); err != nil {
			fmt.Fprintf(output, "  읽기 실패 | %s (%v)\n", source, err)
			continue
		}
		key := strings.ToLower(target)
		if previous, exists := seen[key]; exists {
			if !strings.EqualFold(previous, source) {
				fmt.Fprintf(output, "  경로 중복 | %s → %s\n", source, target)
			}
			continue
		}
		parents := strings.Split(key, "/")
		conflict := folders[key]
		for depth := 1; depth < len(parents); depth++ {
			_, parentIsFile := seen[strings.Join(parents[:depth], "/")]
			conflict = conflict || parentIsFile
		}
		if conflict {
			fmt.Fprintf(output, "  ZIP 경로 충돌 | %s → %s\n", source, target)
			continue
		}
		for depth := 1; depth < len(parents); depth++ {
			folders[strings.Join(parents[:depth], "/")] = true
		}
		seen[key] = source
		entries = append(entries, fileEntry{source: source, target: target})
		fmt.Fprintf(output, "  추가 가능 | %s → %s\n", source, target)
	}
	if len(entries) == 0 {
		return errors.New("압축할 수 있는 파일이 없어요")
	}

	folder, err := os.Getwd()
	if err != nil {
		return err
	}
	if home, err := os.UserHomeDir(); err == nil {
		downloads := filepath.Join(home, "Downloads")
		if info, err := os.Stat(downloads); err == nil && info.IsDir() {
			folder = downloads
		}
	}
	defaultName := filepath.Join(folder, "deploy_"+time.Now().Format("20060102_150405")+".zip")
	fmt.Fprintf(output, "\n저장 경로를 입력하거나 Enter로 기본 위치에 저장하세요.\n기본 위치: %s\n저장 경로 (취소: /취소): ", defaultName)
	line, err := readLine(input)
	if err != nil {
		return err
	}
	if line == "/취소" {
		return nil
	}
	destination := defaultName
	if line != "" {
		destination = unquote(line)
		if filepath.VolumeName(destination) == "" && filepath.Base(destination) == destination {
			destination = filepath.Join(folder, destination)
		}
		destination, err = absolutePath(destination)
		if err != nil {
			return err
		}
		if !strings.EqualFold(filepath.Ext(destination), ".zip") {
			destination += ".zip"
		}
	}
	if err := writeArchive(destination, entries); err != nil {
		return err
	}
	fmt.Fprintf(output, "\n파일 %d개를 압축했어요.\n%s\n", len(entries), destination)
	return nil
}

func main() {
	input := bufio.NewReader(os.Stdin)
	if err := run(input, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "\n", err)
	}
	fmt.Print("\n종료하려면 Enter를 누르세요.")
	input.ReadString('\n')
}
