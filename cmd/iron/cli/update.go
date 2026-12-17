package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/creativeprojects/go-selfupdate"
	"github.com/spf13/cobra"
)

const updateCommandName = "update"

func (a *App) update() *cobra.Command {
	var downgrade bool

	cmd := &cobra.Command{
		Use:          updateCommandName,
		Short:        "Update the binary to the latest version. Might require elevated privileges.",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			exe, err := selfupdate.ExecutablePath()
			if err != nil {
				return err
			}

			return a.Update(cmd.Context(), cmd.OutOrStdout(), exe, downgrade)
		},
	}

	cmd.Flags().BoolVar(&downgrade, "downgrade", false, "Allow to downgrade to the latest release")

	return cmd
}

func (a *App) CheckUpdate(ctx context.Context) {
	if a.updater == nil {
		return
	}

	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	latest, err := a.LatestVersion(checkCtx)
	if err != nil {
		slog.Debug("failed to check for updates", "err", err)

		return
	}

	current := a.Version()

	if latest.LessThanEqual(current) {
		return
	}

	slog.Info("Currently running version", "current", current, "name", a.name, "latest", latest)
}

func (a *App) LatestVersion(ctx context.Context) (*semver.Version, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get user cache dir: %w", err)
	}

	cacheDir = filepath.Join(cacheDir, a.name)

	releaseFile := filepath.Join(cacheDir, "latest-release")

	// Read from cache file
	if fi, err := os.Stat(releaseFile); err == nil && time.Since(fi.ModTime()) < 24*time.Hour {
		payload, err := os.ReadFile(releaseFile)
		if err == nil {
			if latest, err := semver.NewVersion(string(payload)); err == nil {
				return latest, nil
			}

			_ = os.Remove(releaseFile)
		}
	}

	// Retrieve latest release
	latest, found, err := a.updater.DetectLatest(ctx, a.repo)
	if err != nil {
		return nil, fmt.Errorf("error occurred while detecting version: %w", err)
	}

	if !found {
		return nil, fmt.Errorf("latest version for %s/%s could not be found from github repository", runtime.GOOS, runtime.GOARCH)
	}

	// Write to cache file
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		slog.Debug("failed to create dir", "cacheDir", cacheDir, "err", err)
	} else if err := os.WriteFile(releaseFile, []byte(latest.Version()), 0o600); err != nil {
		slog.Debug("failed to write", "releaseFile", releaseFile, "err", err)
	}

	return semver.NewVersion(latest.Version())
}

func (a *App) Update(ctx context.Context, out io.Writer, path string, allowDowngrade bool) error {
	if a.updater == nil {
		return nil
	}

	latest, found, err := a.updater.DetectLatest(ctx, a.repo)
	if err != nil {
		return fmt.Errorf("error occurred while detecting version: %w", err)
	}

	if !found {
		return fmt.Errorf("latest version for %s/%s could not be found from github repository", runtime.GOOS, runtime.GOARCH)
	}

	current := a.Version()

	fmt.Fprintf(out, "Current version: %s\nLatest release:  %s\n", current, latest.Version())

	if latest.LessOrEqual(current.String()) && !allowDowngrade {
		fmt.Fprintln(out, "Nothing to update.")

		return nil
	}

	if err := a.updater.UpdateTo(ctx, latest, path); errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("cannot update binary: path %s is not writable", path)
	} else if err != nil {
		return fmt.Errorf("error occurred while updating binary: %w", err)
	}

	fmt.Fprintf(out, "Successfully updated to version %s.\n", latest.Version())

	return nil
}
