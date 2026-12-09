package main

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user         = syscall.NewLazyDLL("user32.dll")
	kernel       = syscall.NewLazyDLL("kernel32.dll")
	gdi          = syscall.NewLazyDLL("gdi32.dll")
	dialog       = syscall.NewLazyDLL("comdlg32.dll")
	shell        = syscall.NewLazyDLL("shell32.dll")
	ole          = syscall.NewLazyDLL("ole32.dll")
	send         = user.NewProc("SendMessageW")
	createWindow = user.NewProc("CreateWindowExW")
)

const (
	addPaths = 101 + iota
	pickFiles
	pickFolder
	clearFiles
	baseEdit
	saveZip
	pickBase
	layoutSelect
	separatorSelect
)

type windowClass struct {
	style                              uint32
	proc                               uintptr
	classExtra, windowExtra            int32
	instance, icon, cursor, background uintptr
	menuName, className                *uint16
}

type point struct{ x, y int32 }
type message struct {
	window         uintptr
	id             uint32
	wParam, lParam uintptr
	time           uint32
	point          point
	private        uint32
}

type openFileName struct {
	size                         uint32
	owner, instance              uintptr
	filter, customFilter         *uint16
	maxCustomFilter, filterIndex uint32
	file                         *uint16
	maxFile                      uint32
	fileTitle                    *uint16
	maxFileTitle                 uint32
	initialDir, title            *uint16
	flags                        uint32
	fileOffset, extensionOffset  uint16
	defaultExt                   *uint16
	customData, hook             uintptr
	templateName                 *uint16
	reserved                     uintptr
	reservedSize, flagsEx        uint32
}

type browseInfo struct {
	owner, root        uintptr
	displayName, title *uint16
	flags              uint32
	callback, param    uintptr
	image              int32
}

type application struct {
	window, paths, base, tree, summary, save uintptr
	layout, separator                        uintptr
	files                                    []importResult
	entries                                  []fileEntry
}

var app application

func wide(text string) *uint16 {
	pointer, _ := syscall.UTF16PtrFromString(text)
	return pointer
}

func setText(window uintptr, value string) {
	user.NewProc("SetWindowTextW").Call(window, uintptr(unsafe.Pointer(wide(value))))
}

func getText(window uintptr) string {
	length, _, _ := user.NewProc("GetWindowTextLengthW").Call(window)
	buffer := make([]uint16, length+1)
	user.NewProc("GetWindowTextW").Call(window, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	return syscall.UTF16ToString(buffer)
}

func (a *application) notify(text string, errorMessage bool) {
	var icon uintptr = 0x40
	if errorMessage {
		icon = 0x10
	}
	user.NewProc("MessageBoxW").Call(a.window, uintptr(unsafe.Pointer(wide(text))), uintptr(unsafe.Pointer(wide("thepath"))), icon)
}

func (a *application) control(class, text string, id, x, y, w, h int, style, extended uintptr) uintptr {
	const childVisible = 0x50000000
	handle, _, _ := createWindow.Call(extended, uintptr(unsafe.Pointer(wide(class))), uintptr(unsafe.Pointer(wide(text))), childVisible|style,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h), a.window, uintptr(id), 0, 0)
	font, _, _ := gdi.NewProc("GetStockObject").Call(17) // DEFAULT_GUI_FONT
	send.Call(handle, 0x0030, font, 1)                   // WM_SETFONT
	return handle
}

var folderSeparators = []string{"_", "-", "__", "+"}

func (a *application) dropdown(id, x, width int, items []string) uintptr {
	const dropDownList = 0x10000 | 0x200000 | 3 // WS_TABSTOP | WS_VSCROLL | CBS_DROPDOWNLIST
	handle := a.control("COMBOBOX", "", id, x, 258, width, 140, dropDownList, 0)
	for _, item := range items {
		send.Call(handle, 0x0143, 0, uintptr(unsafe.Pointer(wide(item)))) // CB_ADDSTRING
	}
	send.Call(handle, 0x014E, 0, 0) // CB_SETCURSEL
	return handle
}

func (a *application) createControls() {
	const tabStop = 0x10000
	const multilineScroll = 0x200000 | 0x0004 | 0x0040
	a.control("STATIC", "파일 경로를 한 줄에 하나씩 붙여넣으세요.", 0, 16, 14, 650, 22, 0, 0)
	a.paths = a.control("EDIT", "", 0, 16, 40, 700, 100, tabStop|multilineScroll|0x1000, 0x200)
	send.Call(a.paths, 0x00C5, 0, 0) // EM_SETLIMITTEXT
	a.control("BUTTON", "입력 경로 가져오기", addPaths, 16, 150, 150, 28, tabStop, 0)
	a.control("BUTTON", "파일 선택", pickFiles, 174, 150, 105, 28, tabStop, 0)
	a.control("BUTTON", "폴더 선택", pickFolder, 287, 150, 105, 28, tabStop, 0)
	a.control("BUTTON", "초기화", clearFiles, 400, 150, 95, 28, tabStop, 0)
	a.control("STATIC", "ZIP에서 뺄 상위 폴더 (선택 사항) · 폴더 이름(예: a) 또는 전체 경로", 0, 16, 194, 685, 22, 0, 0)
	a.base = a.control("EDIT", "", baseEdit, 16, 219, 561, 25, tabStop|0x0080, 0x200)
	a.control("BUTTON", "기준 폴더 선택", pickBase, 585, 218, 131, 27, tabStop, 0)
	a.control("STATIC", "ZIP 폴더 구조", 0, 16, 262, 95, 22, 0, 0)
	a.layout = a.dropdown(layoutSelect, 117, 172, []string{"경로 유지", "한 폴더로 합치기"})
	a.control("STATIC", "구분자", 0, 305, 262, 55, 22, 0, 0)
	a.separator = a.dropdown(separatorSelect, 365, 86, folderSeparators)
	a.summary = a.control("STATIC", "", 0, 16, 295, 700, 22, 0, 0)
	a.tree = a.control("EDIT", "", 0, 16, 320, 700, 200, tabStop|multilineScroll|0x0800, 0x200)
	a.save = a.control("BUTTON", "ZIP 저장", saveZip, 580, 530, 136, 30, tabStop, 0)
	a.refresh()
}

func (a *application) refresh() {
	var separator string
	var enableSeparator uintptr
	if selection, _, _ := send.Call(a.layout, 0x0147, 0, 0); selection == 1 { // CB_GETCURSEL
		enableSeparator = 1
		if index, _, _ := send.Call(a.separator, 0x0147, 0, 0); index < uintptr(len(folderSeparators)) {
			separator = folderSeparators[index]
		}
	}
	user.NewProc("EnableWindow").Call(a.separator, enableSeparator)
	entries, issues, canSave := preview(a.files, getText(a.base), separator)
	a.entries = nil
	if canSave {
		a.entries = entries
	}
	lines := renderTree(entries)
	if len(issues) > 0 {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, issues...)
	}
	if len(lines) == 0 {
		lines = append(lines, "파일을 가져오면 여기에 ZIP 폴더 구조가 표시돼요.")
	}
	setText(a.tree, strings.Join(lines, "\r\n"))
	setText(a.summary, fmt.Sprintf("ZIP 미리보기 · 파일 %d개 · 확인 필요 %d건", len(entries), len(issues)))
	var enabled uintptr
	if len(a.entries) > 0 {
		enabled = 1
	}
	user.NewProc("EnableWindow").Call(a.save, enabled)
}

func (a *application) add(results []importResult) {
	positions := make(map[string]int, len(a.files)+len(results))
	for i, file := range a.files {
		positions[strings.ToLower(file.source)] = i
	}
	for _, result := range results {
		key := strings.ToLower(result.source)
		if i, ok := positions[key]; ok {
			result.duplicates = a.files[i].duplicates + 1
			a.files[i] = result
			continue
		}
		positions[key] = len(a.files)
		a.files = append(a.files, result)
	}
	a.refresh()
}

func (a *application) selectFiles(save bool) ([]string, error) {
	buffer := make([]uint16, 65536)
	filter := utf16.Encode([]rune("모든 파일\x00*.*\x00\x00"))
	options := openFileName{
		owner: a.window, filter: &filter[0], filterIndex: 1,
		file: &buffer[0], maxFile: uint32(len(buffer)),
		flags: 0x00080000 | 0x00000800 | 0x00000008, // EXPLORER, PATHMUSTEXIST, NOCHANGEDIR
	}
	options.size = uint32(unsafe.Sizeof(options))
	procedure := "GetOpenFileNameW"
	if save {
		procedure = "GetSaveFileNameW"
		copy(buffer, utf16.Encode([]rune("deploy_"+time.Now().Format("20060102_150405")+".zip")))
		filter = utf16.Encode([]rune("ZIP 압축 파일\x00*.zip\x00\x00"))
		options.filter = &filter[0]
		options.defaultExt = wide("zip")
	} else {
		options.flags |= 0x00001000 | 0x00000200 // FILEMUSTEXIST, ALLOWMULTISELECT
	}
	ok, _, _ := dialog.NewProc(procedure).Call(uintptr(unsafe.Pointer(&options)))
	runtime.KeepAlive(options)
	runtime.KeepAlive(buffer)
	if ok == 0 {
		code, _, _ := dialog.NewProc("CommDlgExtendedError").Call()
		if code != 0 {
			return nil, fmt.Errorf("파일 선택 창을 열 수 없어요. 오류 코드: %d", code)
		}
		return nil, nil
	}
	var parts []string
	start := 0
	for i, char := range buffer {
		if char != 0 {
			continue
		}
		if i == start {
			break
		}
		parts = append(parts, syscall.UTF16ToString(buffer[start:i]))
		start = i + 1
	}
	if len(parts) <= 1 {
		return parts, nil
	}
	for i := 1; i < len(parts); i++ {
		parts[i] = filepath.Join(parts[0], parts[i])
	}
	return parts[1:], nil
}

func (a *application) selectFolder(title string) string {
	var label [260]uint16
	options := browseInfo{
		owner: a.window, displayName: &label[0], title: wide(title),
		flags: 0x0041, // RETURNONLYFSDIRS | NEWDIALOGSTYLE
	}
	item, _, _ := shell.NewProc("SHBrowseForFolderW").Call(uintptr(unsafe.Pointer(&options)))
	runtime.KeepAlive(options)
	if item == 0 {
		return ""
	}
	defer ole.NewProc("CoTaskMemFree").Call(item)
	var path [32768]uint16
	ok, _, _ := shell.NewProc("SHGetPathFromIDListEx").Call(item, uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)), 0)
	if ok == 0 {
		a.notify("선택한 폴더의 경로를 가져올 수 없어요.", true)
		return ""
	}
	return syscall.UTF16ToString(path[:])
}

func (a *application) command(id, notification uint16) {
	switch id {
	case addPaths:
		var results []importResult
		for _, line := range strings.FieldsFunc(getText(a.paths), func(r rune) bool { return r == '\n' || r == '\r' }) {
			if strings.TrimSpace(line) != "" {
				results = append(results, importFile(line))
			}
		}
		a.add(results)
		setText(a.paths, "")
	case pickFiles:
		paths, err := a.selectFiles(false)
		if err != nil {
			a.notify(err.Error(), true)
			return
		}
		var results []importResult
		for _, path := range paths {
			results = append(results, importFile(path))
		}
		a.add(results)
	case pickFolder:
		if folder := a.selectFolder("가져올 파일이 들어 있는 폴더를 선택하세요."); folder != "" {
			results := importFolder(folder)
			if len(results) == 0 {
				a.notify("선택한 폴더에 가져올 파일이 없어요.", false)
			}
			a.add(results)
		}
	case clearFiles:
		a.files = nil
		send.Call(a.layout, 0x014E, 0, 0)
		send.Call(a.separator, 0x014E, 0, 0)
		setText(a.paths, "")
		setText(a.base, "")
		a.refresh()
	case pickBase:
		if folder := a.selectFolder("ZIP에 남길 첫 폴더의 바로 위 폴더를 선택하세요."); folder != "" {
			setText(a.base, folder)
			a.refresh()
		}
	case baseEdit:
		if notification == 0x0300 { // EN_CHANGE
			a.refresh()
		}
	case layoutSelect, separatorSelect:
		if notification == 1 { // CBN_SELCHANGE
			a.refresh()
		}
	case saveZip:
		if len(a.entries) == 0 {
			return
		}
		paths, err := a.selectFiles(true)
		if err != nil {
			a.notify(err.Error(), true)
		} else if len(paths) > 0 {
			destination := paths[0]
			if !strings.EqualFold(filepath.Ext(destination), ".zip") {
				destination += ".zip"
			}
			if err := writeArchive(destination, a.entries); err != nil {
				a.notify("ZIP을 저장할 수 없어요. 새 파일명을 선택하거나 파일 상태를 확인해 주세요.\n\n"+err.Error(), true)
			} else {
				a.notify(fmt.Sprintf("파일 %d개를 저장했어요.\n%s", len(a.entries), destination), false)
			}
		}
	}
}

func windowProc(window uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case 0x0111: // WM_COMMAND
		app.command(uint16(wParam), uint16(wParam>>16))
		return 0
	case 0x0002: // WM_DESTROY
		user.NewProc("PostQuitMessage").Call(0)
		return 0
	}
	result, _, _ := user.NewProc("DefWindowProcW").Call(window, uintptr(msg), wParam, lParam)
	return result
}

func main() {
	runtime.LockOSThread()
	ole.NewProc("OleInitialize").Call(0)
	defer ole.NewProc("OleUninitialize").Call()
	instance, _, _ := kernel.NewProc("GetModuleHandleW").Call(0)
	cursor, _, _ := user.NewProc("LoadCursorW").Call(0, 32512)
	class := windowClass{
		proc: syscall.NewCallback(windowProc), instance: instance, cursor: cursor,
		background: 16, className: wide("ThepathWindow"),
	}
	registered, _, _ := user.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&class)))
	if registered == 0 {
		app.notify("프로그램 창을 초기화할 수 없어요.", true)
		return
	}
	app.window, _, _ = createWindow.Call(0, uintptr(unsafe.Pointer(class.className)), uintptr(unsafe.Pointer(wide("thepath — Windows ZIP 생성기"))),
		0x00CA0000, 0x80000000, 0x80000000, 750, 610, 0, 0, instance, 0)
	runtime.KeepAlive(class)
	if app.window == 0 {
		app.notify("프로그램 창을 열 수 없어요.", true)
		return
	}
	app.createControls()
	user.NewProc("ShowWindow").Call(app.window, 1)
	user.NewProc("SetFocus").Call(app.paths)
	var event message
	for {
		result, _, _ := user.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&event)), 0, 0, 0)
		if int32(result) <= 0 {
			return
		}
		handled, _, _ := user.NewProc("IsDialogMessageW").Call(app.window, uintptr(unsafe.Pointer(&event)))
		if handled == 0 {
			user.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&event)))
			user.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&event)))
		}
	}
}
