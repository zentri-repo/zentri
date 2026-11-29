// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/launcher"
)

const (
	maxUpload     = 50 << 20 // bytes
	maxUploadName = 100      // bytes
	maxSuffix     = 1000     // name-1 ... name-999
)

// zentriDir and uploadsDir are relative to the worktree. git ignores
// everything under .zentri, so an upload is never committed.
var (
	zentriDir  = ".zentri"
	uploadsDir = filepath.Join(zentriDir, "uploads")
)

func newUploadCmd(d Deps) *cobra.Command {
	var session string
	cmd := &cobra.Command{
		Use:   "upload FILE",
		Short: "Copy a file into a session's worktree for its agent to read",
		Long: `Copy FILE into .zentri/uploads in the worktree of a session on this
machine, and print the copy's absolute path to give to the agent. git
ignores .zentri, so the copy is never committed.

The session is --session, else $ZENTRI_SESSION_ID, else the only live
session on this machine. FILE must be a regular file of at most 50 MiB, not
a symlink. The copy keeps FILE's name with anything but letters, digits,
'.', '-' and '_' replaced; a name already taken gets -1, -2 and so on.

For an openshell session, zt copies FILE into the sandbox's
.zentri/uploads instead and prints the path the agent sees there. A file
of the same name there is replaced.`,
		Example: `  zt upload ~/Downloads/mockup.png
  zt upload --session 1a2b3c4d spec.pdf`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.upload(cmd.Context(), args[0], session)
		},
	}
	cmd.Flags().StringVar(&session, "session", "", "session ID or its last 4 or more characters (default $ZENTRI_SESSION_ID, then the only live session)")
	return cmd
}

func (d Deps) upload(ctx context.Context, src, session string) error {
	if session == "" {
		session = d.Getenv("ZENTRI_SESSION_ID")
	}
	store, err := local.NewStore(d.Getenv)
	if err != nil {
		return err
	}
	recs, err := store.List()
	if err != nil {
		return err
	}
	rec, err := pickRecord(recs, session, live, "upload")
	if err != nil {
		return err
	}
	if !live(rec) {
		return fmt.Errorf("session %s is done; zt upload copies only into a live session", short(rec.SessionID))
	}
	l, err := d.launcherFor(rec.Launcher)
	if err != nil {
		return err
	}
	if u, ok := l.(launcher.Uploader); ok {
		return d.uploadThrough(ctx, u, rec, src)
	}
	wt := rec.Launcher.Worktree
	if !filepath.IsAbs(wt) {
		return fmt.Errorf("session %s has no worktree on this machine", short(rec.SessionID))
	}
	in, err := openUpload(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	name, err := copyUpload(wt, uploadName(src), in)
	if err != nil {
		return err
	}
	fmt.Fprintln(d.Stdout, filepath.Join(wt, uploadsDir, name))
	return nil
}

// uploadThrough copies src into a private directory first, with the checks
// and limits of a worktree upload, and hands that copy to u. src could be
// swapped for a symlink after the checks, and u would follow it.
func (d Deps) uploadThrough(ctx context.Context, u launcher.Uploader, rec local.Record, src string) error {
	in, err := openUpload(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	stage, err := os.MkdirTemp("", "zentri-upload-")
	if err != nil {
		return fmt.Errorf("upload: %w", err)
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := os.Mkdir(filepath.Join(stage, zentriDir), 0o700); err != nil {
		return fmt.Errorf("upload: %w", err)
	}
	name, err := copyUpload(stage, uploadName(src), in)
	if err != nil {
		return err
	}
	dest, err := u.Upload(ctx, rec.Launcher, filepath.Join(stage, uploadsDir, name), name)
	if err != nil {
		return fmt.Errorf("upload into session %s: %w", short(rec.SessionID), err)
	}
	fmt.Fprintln(d.Stdout, dest)
	return nil
}

// openUpload opens src after checking that it is a regular file, not a
// symlink, and not over the cap. The opened file must be the one checked,
// so a path swapped in between is refused.
func openUpload(src string) (*os.File, error) {
	fi, err := os.Lstat(src)
	if err != nil {
		return nil, fmt.Errorf("upload: %w", err)
	}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return nil, fmt.Errorf("%s is a symlink; upload the file it points to", src)
	case !fi.Mode().IsRegular():
		return nil, fmt.Errorf("%s is not a regular file", src)
	case fi.Size() > maxUpload:
		return nil, tooBig(src)
	}
	f, err := os.Open(src) //nolint:gosec // G304: the file the person asked to upload, checked above.
	if err != nil {
		return nil, fmt.Errorf("upload: %w", err)
	}
	if got, err := f.Stat(); err != nil || !os.SameFile(fi, got) {
		_ = f.Close()
		return nil, fmt.Errorf("%s changed while zt opened it", src)
	}
	return f, nil
}

func tooBig(src string) error {
	return fmt.Errorf("%s is over the %d MiB upload limit", src, maxUpload>>20)
}

// copyUpload writes src into the worktree's uploads directory under name,
// or the first free suffixed form of it, and returns the name used. Every
// path is opened through the worktree root, and the uploads directory must
// be a real directory: a symlink anywhere on the destination is refused,
// never followed.
func copyUpload(worktree, name string, src io.Reader) (string, error) {
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return "", fmt.Errorf("open the session's worktree: %w", err)
	}
	defer func() { _ = root.Close() }()
	dir, err := openUploads(root)
	if err != nil {
		return "", err
	}
	defer func() { _ = dir.Close() }()

	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	tmp := ".upload-" + hex.EncodeToString(nonce[:]) + ".tmp" // a dot name, which uploadName never makes
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("upload: %w", err)
	}
	final, err := func() (string, error) {
		n, err := io.Copy(f, io.LimitReader(src, maxUpload+1))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		switch {
		case err != nil:
			return "", fmt.Errorf("upload: %w", err)
		case n > maxUpload:
			return "", fmt.Errorf("the file grew past the %d MiB upload limit while zt copied it", maxUpload>>20)
		}
		final, err := freeName(dir, name)
		if err != nil {
			return "", err
		}
		// rename replaces a name; it never follows a symlink there.
		if err := dir.Rename(tmp, final); err != nil {
			return "", fmt.Errorf("upload: %w", err)
		}
		return final, nil
	}()
	if err != nil {
		_ = dir.Remove(tmp)
	}
	return final, err
}

// openUploads opens <root>/.zentri/uploads, creating it 0700 when missing.
// .zentri must exist, since its .gitignore keeps uploads out of commits.
func openUploads(root *os.Root) (*os.Root, error) {
	if _, err := realDir(root, zentriDir); errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the worktree has no %s directory; zt upload copies only into a Zentri session's worktree", zentriDir)
	} else if err != nil {
		return nil, err
	}
	fi, err := realDir(root, uploadsDir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := root.Mkdir(uploadsDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("upload: %w", err)
		}
		fi, err = realDir(root, uploadsDir)
	}
	if err != nil {
		return nil, err
	}
	dir, err := root.OpenRoot(uploadsDir)
	if err != nil {
		return nil, fmt.Errorf("upload: %w", err)
	}
	if got, err := dir.Stat("."); err != nil || !os.SameFile(fi, got) {
		_ = dir.Close()
		return nil, fmt.Errorf("%s changed while zt opened it", uploadsDir)
	}
	return dir, nil
}

// realDir returns what name is, refusing anything but a real directory.
func realDir(root *os.Root, name string) (fs.FileInfo, error) {
	fi, err := root.Lstat(name)
	switch {
	case err != nil:
		return nil, err
	case fi.Mode()&fs.ModeSymlink != 0:
		return nil, fmt.Errorf("%s in the worktree is a symlink; zt upload writes only into a real directory", name)
	case !fi.IsDir():
		return nil, fmt.Errorf("%s in the worktree is not a directory", name)
	}
	return fi, nil
}

// freeName returns name, or name-1, name-2 and so on before its extension,
// whichever is not taken in dir by any entry, symlinks included.
func freeName(dir *os.Root, name string) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := range maxSuffix {
		c := name
		if i > 0 {
			c = fmt.Sprintf("%s-%d%s", stem, i, ext)
		}
		_, err := dir.Lstat(c)
		if errors.Is(err, fs.ErrNotExist) {
			return c, nil
		}
		if err != nil {
			return "", fmt.Errorf("upload: %w", err)
		}
	}
	return "", fmt.Errorf("%d uploads already take the name %s", maxSuffix, name)
}

// uploadName is src's base name made safe as one file name: ASCII letters,
// digits, '.', '-' and '_', with other bytes replaced by '_', no leading
// '.' or '-', and at most maxUploadName bytes with a short extension kept.
func uploadName(src string) string {
	var b strings.Builder
	for _, r := range filepath.Base(src) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.TrimLeft(b.String(), ".-")
	if name == "" {
		name = "upload"
	}
	if len(name) > maxUploadName {
		ext := filepath.Ext(name)
		if len(ext) > 16 {
			ext = ""
		}
		name = name[:maxUploadName-len(ext)] + ext
	}
	return name
}
