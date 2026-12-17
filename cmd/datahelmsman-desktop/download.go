package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// downloads turns attachment responses into a native "save as" dialog. A
// webview does not offer to save files served by the embedded handler, so the
// body goes to a temporary file first, then to the place the user picks. The
// page itself stays where it is (204).
func downloads(window func() context.Context, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		diverter := &diverter{ResponseWriter: w}
		defer diverter.cleanup()
		next.ServeHTTP(diverter, r)
		if diverter.file == nil {
			if diverter.failed != nil {
				http.Error(w, diverter.failed.Error(), http.StatusInsufficientStorage)
			}
			return
		}
		diverter.finish(window(), w)
	})
}

type diverter struct {
	http.ResponseWriter
	file     *os.File
	filename string
	failed   error
	written  int64
	decided  bool
}

func (d *diverter) WriteHeader(status int) {
	if d.decided {
		return
	}
	d.decided = true
	disposition := d.Header().Get("Content-Disposition")
	if status == http.StatusOK && strings.HasPrefix(strings.ToLower(disposition), "attachment") {
		_, params, _ := mime.ParseMediaType(disposition)
		d.filename = safeFilename(params["filename"])
		file, err := os.CreateTemp("", "datahelmsman-download-*")
		if err != nil {
			d.failed = err
			return
		}
		d.file = file
		return
	}
	d.ResponseWriter.WriteHeader(status)
}

func (d *diverter) Write(p []byte) (int, error) {
	if !d.decided {
		d.WriteHeader(http.StatusOK)
	}
	if d.file != nil {
		if d.written += int64(len(p)); d.written > maxDownload {
			d.failed = errors.New("the download is larger than the allowed " + "size for saving through the window")
			d.cleanup()
			d.file = nil
			return 0, d.failed
		}
		return d.file.Write(p)
	}
	if d.failed != nil {
		return 0, d.failed
	}
	return d.ResponseWriter.Write(p)
}

// Flush passes streaming responses on; a diverted download needs no flushing.
func (d *diverter) Flush() {
	if flusher, ok := d.ResponseWriter.(http.Flusher); ok && d.file == nil {
		flusher.Flush()
	}
}

func (d *diverter) cleanup() {
	if d.file != nil {
		_ = d.file.Close()
		_ = os.Remove(d.file.Name())
	}
}

func (d *diverter) finish(ctx context.Context, w http.ResponseWriter) {
	header := w.Header()
	header.Del("Content-Disposition")
	header.Del("Content-Type")
	header.Del("Content-Length")
	w.WriteHeader(http.StatusNoContent)
	target, err := runtime.SaveFileDialog(ctx, runtime.SaveDialogOptions{Title: "Save", DefaultFilename: d.filename})
	if err != nil || target == "" {
		return
	}
	if _, err := d.file.Seek(0, io.SeekStart); err != nil {
		slog.Error("download", "error", err)
		return
	}
	out, err := os.Create(target)
	if err != nil {
		slog.Error("download: create target", "error", err)
		_, _ = runtime.MessageDialog(ctx, runtime.MessageDialogOptions{Type: runtime.ErrorDialog, Title: "Save failed", Message: err.Error()})
		return
	}
	_, err = io.Copy(out, d.file)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		slog.Error("download: write", "error", err)
		_, _ = runtime.MessageDialog(ctx, runtime.MessageDialogOptions{Type: runtime.ErrorDialog, Title: "Save failed", Message: err.Error()})
	}
}

// maxDownload bounds what one download may put into the temporary file.
const maxDownload = 4 << 30

// safeFilename keeps the last path element and printable characters, so a
// name from the server cannot steer the save dialog to another directory.
func safeFilename(name string) string {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' {
			return -1
		}
		return r
	}, name)
	if name = strings.Trim(name, ". "); name == "" {
		return "download"
	}
	return name
}
