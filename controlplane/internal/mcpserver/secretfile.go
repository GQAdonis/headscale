package mcpserver

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// secretFileMode is the mode of every file a minted secret is written to.
const secretFileMode = 0o600

// secretFile is an output_file created before a secret is minted, so a
// path that cannot be written never costs an unrecoverable secret.
type secretFile struct {
	path string
	f    *os.File
}

// createSecretFile creates path exclusively with mode 0600. It refuses
// relative paths (they would resolve against the server's working
// directory, not the agent's) and existing files.
func createSecretFile(path string) (*secretFile, error) {
	if path == "" {
		return nil, fmt.Errorf("%w: output_file is required", ErrInvalidArgument)
	}

	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%w: output_file %q must be an absolute path", ErrInvalidArgument, path)
	}

	if err := checkParentDir(filepath.Dir(path)); err != nil {
		return nil, err
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, secretFileMode) //nolint:gosec // G304: the agent chooses where its secret goes; O_EXCL refuses existing files.
	if errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("%w: %q", ErrOutputFileExists, path)
	}

	if err != nil {
		return nil, fmt.Errorf("create output_file: %w", err)
	}

	return &secretFile{path: path, f: f}, nil
}

// checkParentDir refuses a parent directory another user could tamper
// with: a symlink, a directory writable by group or others, or one not
// owned by this process's user. Otherwise someone else could swap the
// directory or race the file in it.
func checkParentDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("%w: output_file directory %q: %w", ErrUnsafeOutputDir, dir, err)
	}

	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("%w: %q is a symlink", ErrUnsafeOutputDir, dir)
	case !info.IsDir():
		return fmt.Errorf("%w: %q is not a directory", ErrUnsafeOutputDir, dir)
	case info.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("%w: %q is writable by group or others", ErrUnsafeOutputDir, dir)
	case !ownedByCurrentUser(info):
		return fmt.Errorf("%w: %q is not owned by the user running headscale-mcp", ErrUnsafeOutputDir, dir)
	}

	return nil
}

// abandon closes and removes the (still empty) file after a failed mint.
func (s *secretFile) abandon() {
	_ = s.f.Close()
	_ = os.Remove(s.path)
}

// write stores secret and closes the file. On failure the file is removed;
// the error never contains the secret.
func (s *secretFile) write(secret string) error {
	_, werr := s.f.WriteString(secret + "\n")
	cerr := s.f.Close()

	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(s.path)

		return fmt.Errorf("write output_file %q: %w", s.path, err)
	}

	return nil
}
