package cli

import (
	"bytes"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wir-drei-digital/grav-cms-cli/internal/api"
)

// maxMultipartBody caps an upload so a wrong path (a disk image, a log file)
// fails locally instead of after minutes on the wire. 64MB matches the per-file
// limit Grav itself enforces on media uploads.
const maxMultipartBody = 64 << 20

// readMultipartBody builds a multipart/form-data body from --file field=@path
// and --field name=value, returning the body and the content type carrying its
// boundary.
func (a *app) readMultipartBody(cmd *cobra.Command) ([]byte, string, error) {
	files, _ := cmd.Flags().GetStringArray("file")
	fields, _ := cmd.Flags().GetStringArray("field")
	if len(files) == 0 && len(fields) == 0 {
		return nil, "", api.Usagef("%s requires --file field=@path (and optionally --field name=value)", cmd.CommandPath())
	}

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, f := range fields {
		name, val, ok := strings.Cut(f, "=")
		if !ok {
			return nil, "", api.Usagef("--field wants name=value, got %q", f)
		}
		if err := w.WriteField(name, val); err != nil {
			return nil, "", api.Usagef("multipart: %v", err)
		}
	}
	for _, f := range files {
		name, ref, ok := strings.Cut(f, "=")
		if !ok || !strings.HasPrefix(ref, "@") {
			return nil, "", api.Usagef("--file wants field=@path, got %q", f)
		}
		path := ref[1:]
		src, err := os.Open(path)
		if err != nil {
			return nil, "", api.Usagef("reading %s: %v", path, err)
		}
		info, err := src.Stat()
		if err != nil {
			src.Close()
			return nil, "", api.Usagef("reading %s: %v", path, err)
		}
		// Size is checked before copying: rejecting a 2GB file should not first
		// pull it into memory.
		if int64(buf.Len())+info.Size() > maxMultipartBody {
			src.Close()
			return nil, "", api.Usagef("multipart body exceeds the 64MB limit")
		}
		part, err := w.CreateFormFile(name, filepath.Base(path))
		if err != nil {
			src.Close()
			return nil, "", api.Usagef("multipart: %v", err)
		}
		_, err = io.Copy(part, src)
		src.Close()
		if err != nil {
			return nil, "", api.Usagef("reading %s: %v", path, err)
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", api.Usagef("multipart: %v", err)
	}
	if buf.Len() > maxMultipartBody {
		return nil, "", api.Usagef("multipart body exceeds the 64MB limit")
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}
