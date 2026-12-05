//go:build windows

package core

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	fileAttributeDirectory    = 0x10
	fileAttributeReparsePoint = 0x400
	fileFlagBackupSemantics   = 0x02000000
	fileFlagOpenReparsePoint  = 0x00200000
	fileShareAll              = 7
	fileListDirectory         = 1
	fileTraverse              = 0x20
	fileReadAttributes        = 0x80
	deleteAccess              = 0x10000
	readControl               = 0x20000
	synchronize               = 0x100000
	genericRead               = 0x80000000
	genericWrite              = 0x40000000
	fileOpen                  = 1
	fileCreate                = 2
	fileOpenIf                = 3
	fileDirectoryFile         = 1
	fileSynchronousIONonAlert = 0x20
	fileNonDirectoryFile      = 0x40
	fileOpenReparsePoint      = 0x00200000
	objectCaseInsensitive     = 0x40
	objectDontReparse         = 0x1000
	directoryAccess           = fileListDirectory | fileTraverse | fileReadAttributes | readControl
)

type unicodeString struct {
	Length, MaximumLength uint16
	Buffer                *uint16
}
type objectAttributes struct {
	Length                   uint32
	RootDirectory            syscall.Handle
	ObjectName               *unicodeString
	Attributes               uint32
	SecurityDescriptor       unsafe.Pointer
	SecurityQualityOfService unsafe.Pointer
}
type ioStatusBlock struct {
	StatusOrPointer uintptr
	Information     uintptr
}
type renameInformation struct {
	ReplaceIfExists byte
	_               [unsafe.Sizeof(uintptr(0)) - 1]byte
	RootDirectory   syscall.Handle
	FileNameLength  uint32
	FileName        [69]uint16
}
type fileBasicInformation struct {
	CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
	FileAttributes                                          uint32
	_                                                       uint32
}
type aclHeader struct {
	Revision, Reserved        byte
	Size, AceCount, Reserved2 uint16
}
type aceHeader struct {
	Type, Flags byte
	Size        uint16
}
type sidLayout struct {
	Revision, SubAuthorityCount byte
	IdentifierAuthority         [6]byte
	SubAuthorities              [6]uint32
}
type guid struct {
	Data1        uint32
	Data2, Data3 uint16
	Data4        [8]byte
}

var (
	ntdll                        = syscall.NewLazyDLL("ntdll.dll")
	ntCreateFile                 = ntdll.NewProc("NtCreateFile")
	ntSetInformationFile         = ntdll.NewProc("NtSetInformationFile")
	rtlNtStatusToDosError        = ntdll.NewProc("RtlNtStatusToDosError")
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	getFileInformationByHandleEx = kernel32.NewProc("GetFileInformationByHandleEx")
	localFree                    = kernel32.NewProc("LocalFree")
	shell32                      = syscall.NewLazyDLL("shell32.dll")
	shGetKnownFolderPath         = shell32.NewProc("SHGetKnownFolderPath")
	ole32                        = syscall.NewLazyDLL("ole32.dll")
	coTaskMemFree                = ole32.NewProc("CoTaskMemFree")
	advapi32                     = syscall.NewLazyDLL("advapi32.dll")
	getSecurityInfo              = advapi32.NewProc("GetSecurityInfo")
	getAce                       = advapi32.NewProc("GetAce")
	equalSid                     = advapi32.NewProc("EqualSid")
)

type workflowDirectory struct {
	file     *os.File
	operator bool
}

func unsafePath(message string) error { return fmt.Errorf("%w: %s", fs.ErrPermission, message) }

func ntResult(status uintptr) error {
	if int32(status) >= 0 {
		return nil
	}
	code, _, _ := rtlNtStatusToDosError.Call(status)
	return syscall.Errno(uint32(code))
}

func openRelative(parent *os.File, name string, access, disposition, options uint32) (*os.File, error) {
	wide, err := syscall.UTF16FromString(name)
	if err != nil {
		return nil, err
	}
	units := wide[:len(wide)-1]
	if len(units)*2 > 0xfffe {
		return nil, fmt.Errorf("workflow path component is too long")
	}
	var nameBuffer *uint16
	if len(units) > 0 {
		nameBuffer = &units[0]
	}
	unicode := unicodeString{Length: uint16(len(units) * 2), MaximumLength: uint16(len(units) * 2), Buffer: nameBuffer}
	attributes := objectAttributes{Length: uint32(unsafe.Sizeof(objectAttributes{})), RootDirectory: syscall.Handle(parent.Fd()), ObjectName: &unicode, Attributes: objectCaseInsensitive | objectDontReparse}
	var handle syscall.Handle
	var status ioStatusBlock
	share := uint32(fileShareAll)
	if disposition == fileCreate {
		share = 0
	}
	ntStatus, _, _ := ntCreateFile.Call(uintptr(unsafe.Pointer(&handle)), uintptr(access|synchronize), uintptr(unsafe.Pointer(&attributes)), uintptr(unsafe.Pointer(&status)), 0, 0, uintptr(share), uintptr(disposition), uintptr(options|fileOpenReparsePoint|fileSynchronousIONonAlert), 0, 0)
	if err = ntResult(ntStatus); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), name), nil
}

func optional(file *os.File, err error) (*os.File, error) {
	if err == nil {
		return file, nil
	}
	if errors.Is(err, fs.ErrNotExist) || os.IsNotExist(err) {
		return nil, nil
	}
	return nil, err
}

func fileAttributes(file *os.File) (uint32, error) {
	var info fileBasicInformation
	ok, _, callErr := getFileInformationByHandleEx.Call(file.Fd(), 0, uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Sizeof(info)))
	if ok == 0 {
		if callErr != syscall.Errno(0) {
			return 0, callErr
		}
		return 0, syscall.GetLastError()
	}
	return info.FileAttributes, nil
}

func trustedSID(sid unsafe.Pointer) bool {
	if sid == nil {
		return false
	}
	authorityNT := [6]byte{0, 0, 0, 0, 0, 5}
	trusted := []sidLayout{
		{Revision: 1, SubAuthorityCount: 1, IdentifierAuthority: authorityNT, SubAuthorities: [6]uint32{18}},
		{Revision: 1, SubAuthorityCount: 2, IdentifierAuthority: authorityNT, SubAuthorities: [6]uint32{32, 544}},
		{Revision: 1, SubAuthorityCount: 6, IdentifierAuthority: authorityNT, SubAuthorities: [6]uint32{80, 956008885, 3418522649, 1831038044, 1853292631, 2271478464}},
	}
	for i := range trusted {
		matched, _, _ := equalSid.Call(uintptr(sid), uintptr(unsafe.Pointer(&trusted[i])))
		if matched != 0 {
			return true
		}
	}
	return false
}

func requireProtected(file *os.File) error {
	var owner, dacl, descriptor unsafe.Pointer
	code, _, _ := getSecurityInfo.Call(file.Fd(), 1, 5, uintptr(unsafe.Pointer(&owner)), 0, uintptr(unsafe.Pointer(&dacl)), 0, uintptr(unsafe.Pointer(&descriptor)))
	if descriptor != nil {
		defer localFree.Call(uintptr(descriptor))
	}
	if code != 0 {
		return syscall.Errno(code)
	}
	denied := func() error {
		return unsafePath("operator workflow paths must be administrator-owned and not writable by ordinary users")
	}
	if !trustedSID(owner) || dacl == nil {
		return denied()
	}
	acl := (*aclHeader)(dacl)
	const accessAllowedACE = 0
	const accessDeniedACE = 1
	const inheritOnlyACE = 8
	const mutationMask = uint32(0x10000000 | genericWrite | deleteAccess | 0xC0000 | 0x156)
	for index := uint32(0); index < uint32(acl.AceCount); index++ {
		var ace unsafe.Pointer
		result, _, _ := getAce.Call(uintptr(dacl), uintptr(index), uintptr(unsafe.Pointer(&ace)))
		if result == 0 {
			return syscall.GetLastError()
		}
		header := (*aceHeader)(ace)
		if header.Flags&inheritOnlyACE != 0 || header.Type == accessDeniedACE {
			continue
		}
		if header.Type != accessAllowedACE || header.Size < 8 {
			return denied()
		}
		mask := *(*uint32)(unsafe.Add(ace, 4))
		if mask&mutationMask != 0 && !trustedSID(unsafe.Add(ace, 8)) {
			return denied()
		}
	}
	return nil
}

func openRoot(path string, operator bool) (*workflowDirectory, error) {
	wide, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := syscall.CreateFile(wide, directoryAccess|synchronize, fileShareAll, nil, syscall.OPEN_EXISTING, fileFlagBackupSemantics|fileFlagOpenReparsePoint, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	attrs, err := fileAttributes(file)
	if err != nil {
		file.Close()
		return nil, err
	}
	if attrs&fileAttributeDirectory == 0 || attrs&fileAttributeReparsePoint != 0 {
		file.Close()
		return nil, unsafePath("workflow directories must not be reparse points")
	}
	dir := &workflowDirectory{file: file, operator: operator}
	if operator {
		if err := requireProtected(file); err != nil {
			file.Close()
			return nil, err
		}
	}
	return dir, nil
}

func projectRoot(cwd string) (*workflowDirectory, error) {
	canonical, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, err
	}
	return openRoot(canonical, false)
}

func programFiles() (string, error) {
	id := guid{Data1: 0x905e63b6, Data2: 0xc1bf, Data3: 0x494e, Data4: [8]byte{0xb2, 0x9c, 0x65, 0xb7, 0x32, 0xd3, 0xd2, 0x1a}}
	var path *uint16
	status, _, _ := shGetKnownFolderPath.Call(uintptr(unsafe.Pointer(&id)), 0, 0, uintptr(unsafe.Pointer(&path)))
	if int32(status) < 0 {
		if path != nil {
			coTaskMemFree.Call(uintptr(unsafe.Pointer(path)))
		}
		return "", syscall.Errno(uint32(status))
	}
	if path == nil {
		return "", fmt.Errorf("Program Files known folder returned an empty path")
	}
	defer coTaskMemFree.Call(uintptr(unsafe.Pointer(path)))
	length := 0
	for length < 32768 && *(*uint16)(unsafe.Add(unsafe.Pointer(path), uintptr(length)*unsafe.Sizeof(*path))) != 0 {
		length++
	}
	if length == 32768 {
		return "", fmt.Errorf("Program Files known folder path is not terminated")
	}
	return syscall.UTF16ToString(unsafe.Slice(path, length)), nil
}

func operatorRoot() (*workflowDirectory, error) {
	path, err := programFiles()
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) {
		return nil, unsafePath("invalid Program Files known folder path")
	}
	volume := filepath.VolumeName(path)
	if volume == "" {
		return nil, unsafePath("invalid Program Files known folder path")
	}
	volumeRoot := volume + string(filepath.Separator)
	current, err := openRoot(volumeRoot, false)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(volumeRoot, path)
	if err != nil {
		current.Close()
		return nil, err
	}
	for _, component := range strings.Split(rel, string(filepath.Separator)) {
		if component == "" || component == "." {
			continue
		}
		next, openErr := current.openDir(component, false)
		current.Close()
		if openErr != nil {
			return nil, openErr
		}
		if next == nil {
			return nil, unsafePath("invalid Program Files known folder path")
		}
		current = next
	}
	current.operator = true
	if err := requireProtected(current.file); err != nil {
		current.Close()
		return nil, err
	}
	agent, err := current.openDir("Beehive", false)
	current.Close()
	if err != nil || agent == nil {
		return nil, err
	}
	workflows, err := agent.openDir("workflows", false)
	agent.Close()
	return workflows, err
}

func openWorkflowDirectory(path string, operator bool) (*workflowDirectory, error) {
	if operator && path == "" {
		return operatorRoot()
	}
	return openRoot(path, operator)
}

func (d *workflowDirectory) Close() error { return d.file.Close() }

func (d *workflowDirectory) openDir(name string, create bool) (*workflowDirectory, error) {
	if !safeWorkflowRelative(name) {
		return nil, fs.ErrPermission
	}
	disposition := uint32(fileOpen)
	if create {
		disposition = fileOpenIf
	}
	file, err := optional(openRelative(d.file, name, directoryAccess, disposition, fileDirectoryFile))
	if err != nil || file == nil {
		return nil, err
	}
	attrs, err := fileAttributes(file)
	if err != nil {
		file.Close()
		return nil, err
	}
	if attrs&fileAttributeDirectory == 0 || attrs&fileAttributeReparsePoint != 0 {
		file.Close()
		return nil, unsafePath("workflow directories must not be reparse points")
	}
	child := &workflowDirectory{file: file, operator: d.operator}
	if child.operator {
		if err := requireProtected(file); err != nil {
			file.Close()
			return nil, err
		}
	}
	return child, nil
}

func (d *workflowDirectory) contains(name string) (bool, error) {
	if !safeWorkflowRelative(name) {
		return false, fs.ErrPermission
	}
	file, err := optional(openRelative(d.file, name, fileReadAttributes, fileOpen, 0))
	if err != nil {
		return false, err
	}
	if file == nil {
		return false, nil
	}
	return true, file.Close()
}

func (d *workflowDirectory) openFile(name string) (*os.File, error) {
	if !safeWorkflowRelative(name) {
		return nil, fs.ErrPermission
	}
	file, err := optional(openRelative(d.file, name, genericRead, fileOpen, fileNonDirectoryFile))
	if err != nil || file == nil {
		return file, err
	}
	attrs, err := fileAttributes(file)
	if err != nil {
		file.Close()
		return nil, err
	}
	if attrs&fileAttributeDirectory != 0 || attrs&fileAttributeReparsePoint != 0 {
		file.Close()
		return nil, unsafePath("workflow entries must be regular files, not reparse points")
	}
	if d.operator {
		if err := requireProtected(file); err != nil {
			file.Close()
			return nil, err
		}
	}
	return file, nil
}

func setInfo[T any](file *os.File, info *T, class uint32) error {
	var status ioStatusBlock
	result, _, _ := ntSetInformationFile.Call(file.Fd(), uintptr(unsafe.Pointer(&status)), uintptr(unsafe.Pointer(info)), unsafe.Sizeof(*info), uintptr(class))
	return ntResult(result)
}

func (d *workflowDirectory) publish(name string, contents []byte) error {
	if !safeWorkflowRelative(name) {
		return fs.ErrPermission
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	temporary := ".workflow-" + hex.EncodeToString(nonce[:]) + ".tmp"
	file, err := openRelative(d.file, temporary, genericWrite|deleteAccess, fileCreate, fileNonDirectoryFile)
	if err != nil {
		return err
	}
	defer file.Close()
	for len(contents) > 0 {
		n, writeErr := file.Write(contents)
		if n > 0 {
			contents = contents[n:]
		}
		if writeErr != nil {
			_ = setInfo(file, new(byte), 13)
			return writeErr
		}
		if n == 0 {
			_ = setInfo(file, new(byte), 13)
			return io.ErrShortWrite
		}
	}
	if err := file.Sync(); err != nil {
		_ = setInfo(file, new(byte), 13)
		return err
	}
	wide, err := syscall.UTF16FromString(name)
	if err != nil {
		_ = setInfo(file, new(byte), 13)
		return err
	}
	wide = wide[:len(wide)-1]
	if len(wide) > len(renameInformation{}.FileName) {
		_ = setInfo(file, new(byte), 13)
		return fmt.Errorf("workflow path component is too long")
	}
	rename := renameInformation{FileNameLength: uint32(len(wide) * 2)}
	copy(rename.FileName[:], wide)
	if err := setInfo(file, &rename, 10); err != nil {
		_ = setInfo(file, new(byte), 13)
		return err
	}
	return nil
}

func (d *workflowDirectory) forEachFile(visit func(string)) error {
	entries, err := d.file.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		file, err := optional(openRelative(d.file, entry.Name(), fileReadAttributes, fileOpen, 0))
		if err != nil {
			return err
		}
		if file == nil {
			continue
		}
		attrs, attrErr := fileAttributes(file)
		closeErr := file.Close()
		if attrErr != nil {
			return attrErr
		}
		if closeErr != nil {
			return closeErr
		}
		if attrs&(fileAttributeDirectory|fileAttributeReparsePoint) == 0 {
			visit(entry.Name())
		}
	}
	return nil
}

func safeWorkflowRelative(name string) bool {
	return name != "" && !filepath.IsAbs(name) && !strings.HasPrefix(filepath.Clean(name), ".."+string(filepath.Separator)) && filepath.Clean(name) != ".."
}
