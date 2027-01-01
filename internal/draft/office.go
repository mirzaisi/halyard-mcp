package draft

// Office documents (.docx, .xlsx, .pptx) and .zip archives are ZIP files.
// They are read with the standard library's archive/zip: an office file must
// declare the main part of its own kind in [Content_Types].xml and hold no
// macros; a .zip must not hold files whose names are refused on their own
// (keys, .env files, credential files).

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strings"
)

// MIME types of the office and archive attachments.
const (
	MIMEDocx = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	MIMEXlsx = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	MIMEPptx = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	MIMECSV  = "text/csv"
	MIMEZip  = "application/zip"
)

// ErrMacro: an office file with macros (or another office kind renamed to
// one that has none) is never sent.
var ErrMacro = errors.New("office files with macros (.docm, .xlsm, .pptm and the like, also when renamed) are never sent")

// officeMain is the content type of the main part each office kind must have.
var officeMain = map[string]string{
	MIMEDocx: "application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml",
	MIMEXlsx: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml",
	MIMEPptx: "application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml",
}

// maxContentTypes caps the bytes read from [Content_Types].xml.
const maxContentTypes = 1 << 20

func openZip(data []byte) (*zip.Reader, bool) {
	if !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		return nil, false
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil { // also ErrInsecurePath: names that climb out of the folder
		return nil, false
	}
	for _, f := range z.File {
		if !zipNameOK(f.Name) {
			return nil, false
		}
	}
	return z, true
}

// zipNameOK refuses absolute, climbing and hidden-character names.
func zipNameOK(n string) bool {
	if n == "" || strings.ContainsFunc(n, HiddenRune) || strings.Contains(n, `\`) || strings.HasPrefix(n, "/") {
		return false
	}
	for _, part := range strings.Split(n, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// checkOffice reports whether data is an office file of kind mime, and
// ErrMacro when it holds macros or is another (macro) kind.
func checkOffice(mime string, data []byte) (bool, error) {
	z, ok := openZip(data)
	if !ok {
		return false, nil
	}
	var types *zip.File
	for _, f := range z.File {
		low := strings.ToLower(f.Name)
		if strings.HasSuffix(low, "vbaproject.bin") || strings.HasSuffix(low, "vbadata.xml") || strings.HasPrefix(low, "macros/") {
			return false, ErrMacro
		}
		if f.Name == "[Content_Types].xml" {
			types = f
		}
	}
	if types == nil {
		return false, nil
	}
	r, err := types.Open()
	if err != nil {
		return false, nil
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, maxContentTypes+1))
	if err != nil || len(raw) > maxContentTypes {
		return false, nil
	}
	var ct struct {
		Defaults []struct {
			ContentType string `xml:"ContentType,attr"`
		} `xml:"Default"`
		Overrides []struct {
			PartName    string `xml:"PartName,attr"`
			ContentType string `xml:"ContentType,attr"`
		} `xml:"Override"`
	}
	if xml.Unmarshal(raw, &ct) != nil {
		return false, nil
	}
	main := false
	all := make([]string, 0, len(ct.Defaults)+len(ct.Overrides))
	for _, d := range ct.Defaults {
		all = append(all, d.ContentType)
	}
	for _, o := range ct.Overrides {
		all = append(all, o.ContentType)
		if o.ContentType == officeMain[mime] {
			main = true
		}
	}
	for _, t := range all {
		low := strings.ToLower(t)
		if strings.Contains(low, "macroenabled") || strings.Contains(low, "vbaproject") || strings.Contains(low, "ms-office.activex") {
			return false, ErrMacro
		}
	}
	return main, nil
}

// checkZip reports whether data is a .zip archive, and ErrSecret when a file
// inside it has a name that is refused on its own.
func checkZip(data []byte) (bool, error) {
	z, ok := openZip(data)
	if !ok {
		return false, nil
	}
	for _, f := range z.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		if secretName(path.Base(f.Name)) {
			return false, ErrSecret
		}
	}
	return true, nil
}
