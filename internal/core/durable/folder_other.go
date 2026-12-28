//go:build !windows

package durable

// Folder access requires the Windows NTFS handle operations.
type Folder struct{}
type FolderChange struct{ Before []byte }

func FolderAppData() ([]string, error) { return nil, errFolderUnsupported }

func InspectFolder(string, FolderProtection) (FolderLocation, error) {
	return FolderLocation{}, errFolderUnsupported
}

func OpenFolder(FolderLocation, FolderProtection) (*Folder, error) {
	return nil, errFolderUnsupported
}

func (*Folder) Close() error { return errFolderUnsupported }

func (*Folder) Read(string, int64) ([]byte, error) { return nil, errFolderUnsupported }

func (*Folder) ReadCommandFile(string, int64) ([]byte, error) { return nil, errFolderUnsupported }

func (*Folder) List(string, int64) (FolderListing, error) {
	return FolderListing{}, errFolderUnsupported
}

func (*Folder) ListCommandFiles(string) (FolderListing, error) {
	return FolderListing{}, errFolderUnsupported
}

func (*Folder) Observe(string) (FolderState, error) { return FolderState{}, errFolderUnsupported }

func (*Folder) PrepareCreate(string, string) (*FolderChange, error) {
	return nil, errFolderUnsupported
}

func (*Folder) PrepareReplace(string, [32]byte, string) (*FolderChange, error) {
	return nil, errFolderUnsupported
}

func (*Folder) PrepareRename(string, string, [32]byte) (*FolderChange, error) {
	return nil, errFolderUnsupported
}

func (*Folder) PrepareDelete(string, [32]byte) (*FolderChange, error) {
	return nil, errFolderUnsupported
}

func (*FolderChange) Apply(string, func() bool) (bool, error) {
	return false, errFolderUnsupported
}

func (*FolderChange) Close() error { return errFolderUnsupported }

func (*Folder) RemoveTemporary(string, string) (bool, error) { return false, errFolderUnsupported }
