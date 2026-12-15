package realfs

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	iofs "io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/xattr"
	"golang.org/x/text/unicode/norm"

	"dedup/fs"
)

type FS struct {
	root string
}

func New(path string) *FS {
	return &FS{root: path}
}

func (fsys *FS) Root() string {
	return fsys.root
}

func (fsys *FS) Scan(events fs.Events) {
	go fsys.scan(events)
}

func (fsys *FS) Remove(path string) {
	err := os.Remove(filepath.Join(fsys.root, path))
	if err != nil {
		log.Printf("failed to remove file %q: %#v", path, err)
	}
	log.Println("removed", path)
}

func (fsys *FS) scan(events fs.Events) {
	metas := fs.FileMetas{}

	defer func() {
		events.Send(fs.ArchiveHashed{})
	}()

	osfs := os.DirFS(fsys.root)
	err := iofs.WalkDir(osfs, ".", func(path string, d iofs.DirEntry, err error) error {
		if d.IsDir() && strings.HasPrefix(d.Name(), "~~~") {
			return iofs.SkipDir
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}

		if err != nil {
			log.Printf("Error: failed to scan archive %q: %#v\n", fsys.root, err)
			return nil
		}

		info, err := d.Info()
		if err != nil {
			log.Printf("Error: failed to scan archive %q: %#v\n", fsys.root, err)
			return nil
		}

		size := int(info.Size())
		if size == 0 {
			return nil
		}

		modTime := info.ModTime()
		modTime = modTime.UTC().Round(time.Second)

		path = norm.NFC.String(path)
		fullPath := filepath.Join(fsys.root, path)
		file := &fs.FileMeta{
			Path:    path,
			Size:    size,
			ModTime: modTime,
			Hash:    hashFile(fullPath, info),
		}

		metas = append(metas, *file)

		return nil
	})

	if err != nil {
		log.Printf("Error: failed to scan archive %q: %#v\n", fsys.root, err)
		return
	}

	events.Send(metas)
}

func AbsPath(path string) (string, error) {
	var err error
	path, err = filepath.Abs(path)
	path = norm.NFC.String(path)
	if err != nil {
		return "", err
	}

	_, err = os.Stat(path)
	if err != nil {
		return "", err
	}
	return path, nil
}

const fileMetaFields = 4
const fileMetaVersion = "v1"
const bufSize int64 = 256 * 1024

func hashFile(path string, info iofs.FileInfo) string {
	meta := getMeta(path)
	record := strings.Split(meta, ",")
	if len(record) == fileMetaFields {
		version := record[0]
		size, _ := strconv.ParseInt(record[1], 10, 64)
		modTime, _ := time.Parse(time.RFC3339, record[2])
		modTime = modTime.UTC().Round(time.Second)
		hash := record[3]
		if version == fileMetaVersion && size == info.Size() && modTime.Equal(info.ModTime().UTC().Round(time.Second)) && hash != "" {
			return hash
		}
	}

	hash := sha256.New()
	hash.Write([]byte(fileMetaVersion))

	buf := make([]byte, bufSize)
	binary.LittleEndian.PutUint64(buf, uint64(info.Size()))
	hash.Write(buf[:8])

	file, err := os.Open(path)
	if err != nil {
		panic(err)
	}
	defer file.Close()

	offset := bufSize
	if info.Size() > 2*bufSize {
		offset = info.Size() - bufSize
	}
	nr, er := file.Read(buf)
	if er != nil && er != io.EOF {
		panic(er)
	}
	hash.Write(buf[:nr])
	if info.Size() > bufSize {
		nr, er := file.ReadAt(buf, offset)
		if er != nil && er != io.EOF {
			panic(er)
		}
		hash.Write(buf[:nr])
	}
	strHash := base64.RawURLEncoding.EncodeToString(hash.Sum(nil))
	setFileHash(path, info.Size(), info.ModTime(), strHash)
	return strHash
}

func setFileHash(path string, size int64, modTime time.Time, hash string) {
	meta := fmt.Sprintf("%s,%d,%s,%s", fileMetaVersion, size, modTime.UTC().Round(time.Second).Format(time.RFC3339), hash)
	setMeta(path, meta)
}

const metaName = ".dup.meta."

func getMeta(path string) string {
	data, _ := xattr.Get(path, metaName)
	return string(data)
}

func setMeta(path string, value string) {
	xattr.Set(path, metaName, []byte(value))
}
