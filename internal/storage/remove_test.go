package storage_test

import (
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/storage"
)

// RemoveFile is what agents delete with: it must never take a folder's content.
func TestRemoveFileLeavesFoldersAlone(t *testing.T) {
	for name, open := range map[string]func(t *testing.T) (storage.FS, string){
		"local": func(t *testing.T) (storage.FS, string) { return localFS(t), "" },
		"sftp":  func(t *testing.T) (storage.FS, string) { return openSFTP(t, t.TempDir()), "" },
		"s3":    func(t *testing.T) (storage.FS, string) { return fakeS3(t, ""), "bucket" },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			fs, root := open(t)
			if root != "" {
				if err := fs.Mkdir(ctx, root); err != nil {
					t.Fatal(err)
				}
			}
			dir := storage.Join(root, "dir")
			if err := fs.Mkdir(ctx, dir); err != nil {
				t.Fatal(err)
			}
			write(t, fs, dir+"/keep", "one")
			write(t, fs, dir+"/gone", "two")
			for _, folder := range []string{root, dir} {
				if folder == "" {
					continue
				}
				if err := fs.RemoveFile(ctx, folder); err == nil {
					t.Errorf("removed %q", folder)
				}
			}
			if err := fs.RemoveFile(ctx, dir+"/gone"); err != nil {
				t.Fatal(err)
			}
			if got := content(t, fs, dir+"/keep"); got != "one" {
				t.Errorf("keep = %q", got)
			}
			if _, err := storage.Stat(ctx, fs, dir+"/gone"); err == nil {
				t.Error("the file is still there")
			}
		})
	}
}
