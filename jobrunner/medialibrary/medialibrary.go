package medialibrary

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/go-logr/logr"
)

const (
	// DefaultLibraryRootPath is where the initialization Job mounts the MediaLibrary PVC.
	DefaultLibraryRootPath = "/library"

	moviesFolder = "movies"
	tvFolder     = "tv"
	musicFolder  = "music"
)

// Options contains all possible settings.
type Options struct {
	EnableConfigureLibrary bool

	LibraryRootPath string
}

func MediaLibrary(log logr.Logger, options *Options) error {
	if options == nil {
		return errors.New("MediaLibrary options are required")
	}
	if options.EnableConfigureLibrary {
		return configureLibrary(log, options.LibraryRootPath)
	}
	return nil
}

func configureLibrary(log logr.Logger, libraryRoot string) error {
	log.V(1).Info("Configuring media library", "path", libraryRoot)

	info, err := os.Stat(libraryRoot)
	if err != nil {
		return fmt.Errorf("unable to access media library root %q: %w", libraryRoot, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("media library root %q is not a directory", libraryRoot)
	}

	// Create folders if they do not exist.
	folders := []string{moviesFolder, tvFolder, musicFolder}
	var folderErrors []error
	for _, folder := range folders {
		folderPath := filepath.Join(libraryRoot, folder)
		info, err := os.Lstat(folderPath)
		created := false
		switch {
		case err == nil:
			if !info.IsDir() {
				folderErrors = append(folderErrors, fmt.Errorf("media library folder %q is not a directory", folderPath))
				continue
			}
		case !errors.Is(err, os.ErrNotExist):
			folderErrors = append(folderErrors, fmt.Errorf("unable to access media library folder %q: %w", folderPath, err))
			continue
		default:
			if err := os.Mkdir(folderPath, 0700); err != nil {
				folderErrors = append(folderErrors, fmt.Errorf("unable to create media library folder %q: %w", folderPath, err))
				continue
			}
			created = true
		}
		if err := configureSharedFolder(folderPath); err != nil {
			folderErrors = append(folderErrors, err)
			continue
		}
		if created {
			log.Info("Media library folder created", "path", folderPath)
		}
	}
	return errors.Join(folderErrors...)
}

func configureSharedFolder(path string) error {
	dir, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return fmt.Errorf("unable to open media library folder %q: %w", path, err)
	}
	defer func() { _ = dir.Close() }()

	info, err := dir.Stat()
	if err != nil {
		return fmt.Errorf("unable to inspect media library folder %q: %w", path, err)
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(owner.Gid) != os.Getegid() {
		return fmt.Errorf("media library folder %q is not owned by shared group %d", path, os.Getegid())
	}
	const mode = os.ModeSetgid | 0770
	const mask = os.ModePerm | os.ModeSetgid | os.ModeSetuid | os.ModeSticky
	if info.Mode()&mask != mode {
		if err := dir.Chmod(mode); err != nil {
			return fmt.Errorf("unable to set shared group permissions on %q: %w", path, err)
		}
		info, err = dir.Stat()
		if err != nil {
			return fmt.Errorf("unable to verify shared group permissions on %q: %w", path, err)
		}
		if info.Mode()&mask != mode {
			return fmt.Errorf("media library folder %q did not retain mode 2770", path)
		}
	}
	return nil
}
