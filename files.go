package main

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const maxProject = 64 << 30
const maxPicture = 4 << 30

// complete tells whether a picture was written to its end, as far as its
// format shows that.
func complete(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("the picture is empty")
	}
	start := make([]byte, 4)
	if _, err := io.ReadFull(f, start); err != nil {
		return errors.New("the picture is too short")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	starts := func(any ...string) error {
		for _, s := range any {
			if strings.HasPrefix(string(start), s) {
				return nil
			}
		}
		return errors.New("the file isn't the picture its name says")
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		if _, err := png.DecodeConfig(f); err != nil {
			return err
		}
		return ends(f, "\x00\x00\x00\x00IEND\xae\x42\x60\x82")
	case ".jpg", ".jpeg":
		if _, err := jpeg.DecodeConfig(f); err != nil {
			return err
		}
		return ends(f, "\xff\xd9")
	case ".exr":
		return starts("\x76\x2f\x31\x01")
	case ".tif", ".tiff":
		return starts("II*\x00", "MM\x00*", "II+\x00", "MM\x00+")
	case ".psd":
		return starts("8BPS")
	case ".dpx":
		return starts("SDPX", "XPDS")
	}
	return nil
}

func ends(f *os.File, mark string) error {
	if _, err := f.Seek(-int64(len(mark)), io.SeekEnd); err != nil {
		return err
	}
	last := make([]byte, len(mark))
	if _, err := io.ReadFull(f, last); err != nil || !bytes.Equal(last, []byte(mark)) {
		return errors.New("the picture stops before its end")
	}
	return nil
}

func inspect(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, f)
	return n, hex.EncodeToString(hash.Sum(nil)), err
}

func receive(r io.Reader, path string, m message, limit int64) error {
	if m.Size <= 0 || m.Size > limit || len(m.Digest) != 64 {
		return errors.New("invalid payload header")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, writeErr := io.CopyN(io.MultiWriter(f, hash), r, m.Size)
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("the transfer broke off: %w", err)
	}
	if hex.EncodeToString(hash.Sum(nil)) != m.Digest {
		_ = os.Remove(path)
		return errors.New("the file changed on its way")
	}
	return nil
}

func send(w io.Writer, path string, size int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.CopyN(w, f, size)
	return err
}

// publish moves a finished file into place and never replaces another one.
// External disks and network folders may not know hard links.
func publish(from, to string) error {
	err := os.Link(from, to)
	if err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s already exists", to)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(from, to)
}

// pack puts files, named relative to folder, into a tar archive.
func packFiles(folder string, names []string, to string) error {
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	archive := tar.NewWriter(out)
	add := func(name string) error {
		f, err := os.Open(filepath.Join(folder, name))
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if err := archive.WriteHeader(&tar.Header{Name: filepath.ToSlash(name), Mode: 0o600, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
			return err
		}
		_, err = io.CopyN(archive, f, info.Size())
		return err
	}
	for _, name := range names {
		if err := add(name); err != nil {
			out.Close()
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return errors.Join(archive.Close(), out.Close())
}

func unpackFiles(from, folder string) error {
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	archive := tar.NewReader(f)
	for {
		entry, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.FromSlash(entry.Name)
		if entry.Typeflag != tar.TypeReg || !filepath.IsLocal(name) {
			return fmt.Errorf("unexpected entry in the project: %s", entry.Name)
		}
		path := filepath.Join(folder, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, archive)
		if err := errors.Join(err, out.Close()); err != nil {
			return err
		}
	}
}

// filesIn lists a project's folder for sending. Links are named, not
// followed: they could lead anywhere on this computer.
func filesIn(folder, except string) (names, links []string, err error) {
	err = filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(folder, path)
		if err != nil {
			return err
		}
		switch {
		case path == except && path != folder, entry.IsDir() && (entry.Name() == ".git" || entry.Name() == "Flock Renders"):
			return filepath.SkipDir
		case entry.IsDir() || entry.Name() == ".DS_Store":
		case entry.Type().IsRegular():
			names = append(names, name)
		default:
			links = append(links, name)
		}
		return nil
	})
	return names, links, err
}

var numbered = regexp.MustCompile(`^(.*?)(\d+)(\.[^.]+)$`)

// sceneFor gives the file that holds one frame, for renderers that keep every
// frame in a file of its own: shot.0001.ass, shot.0002.ass and so on.
func sceneFor(project string, frame int) string {
	parts := numbered.FindStringSubmatch(filepath.Base(project))
	if parts == nil {
		return project
	}
	return filepath.Join(filepath.Dir(project), fmt.Sprintf("%s%0*d%s", parts[1], len(parts[2]), frame, parts[3]))
}

type picture struct {
	path, name string
	frame      int
}

// collect finds what a renderer wrote and says which frame each file shows.
// A renderer's own names stay when it saves more than one file per frame.
func collect(folder string, kind string, first, last int) ([]picture, error) {
	names, _, err := filesIn(folder, "")
	if err != nil {
		return nil, err
	}
	var found []picture
	per := map[int]int{}
	for _, name := range names {
		frame := first
		if kind == kindRange {
			parts := numbered.FindStringSubmatch(filepath.Base(name))
			if parts == nil {
				if first != last {
					return nil, fmt.Errorf("the renderer saved %s, which has no frame number", name)
				}
			} else if frame, err = strconv.Atoi(parts[2]); err != nil || frame < first || frame > last {
				return nil, fmt.Errorf("the renderer saved %s, but frames %d to %d were asked for", name, first, last)
			}
		}
		path := filepath.Join(folder, name)
		if err := complete(path); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		found = append(found, picture{path, name, frame})
		per[frame]++
	}
	for frame := first; frame <= last; frame++ {
		if per[frame] == 0 {
			return nil, fmt.Errorf("the renderer finished without saving frame %d", frame)
		}
	}
	for i, p := range found {
		if per[p.frame] == 1 {
			found[i].name = frameName(p.frame, filepath.Ext(p.name))
		} else if kind == kindStill {
			ext := filepath.Ext(p.name)
			found[i].name = fmt.Sprintf("%s_%04d%s", strings.TrimSuffix(p.name, ext), p.frame, ext)
		}
	}
	return found, nil
}

func frameName(frame int, ext string) string {
	return fmt.Sprintf("frame_%04d%s", frame, strings.ToLower(ext))
}
