package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kuleuven/iron"
	"golang.org/x/term"
)

type suppressSetupKey struct{}

var errSetupFailed = errors.New("iRODS environment setup failed")

const setupNative = "native"

func setupMissingEnvironment(ctx context.Context, path string) (result error) {
	defer func() {
		if result != nil {
			result = fmt.Errorf("%w: %w", errSetupFailed, result)
		}
	}()

	app, _ := ctx.Value(appKey).(*App)
	if ctx.Value(suppressSetupKey{}) == true || app != nil && app.NonInteractive {
		return fmt.Errorf("configuration file %s does not exist; interactive setup is disabled", path)
	}

	var prompt iron.Prompt

	if app != nil {
		prompt = app.Prompt
	}

	if prompt == nil {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return fmt.Errorf("configuration file %s does not exist and stdin is not a terminal", path)
		}

		prompt = iron.StdPrompt
	}

	if err := prompt.Print(fmt.Sprintf("iRODS configuration not found at %s. Configure the environment:", path)); err != nil {
		return fmt.Errorf("cannot start environment setup: %w", err)
	}

	env, err := promptEnvironment(ctx, prompt)
	if err != nil {
		return fmt.Errorf("cannot configure iRODS environment: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	if err := writeNewEnvironment(path, env); err != nil {
		return fmt.Errorf("cannot create iRODS configuration %s: %w", path, err)
	}

	return nil
}

func promptEnvironment(ctx context.Context, prompt iron.Prompt) (iron.Env, error) {
	var env iron.Env

	username := ""

	if current, err := user.Current(); err == nil {
		username = current.Username
	}

	var err error

	if env.Host, err = askSetting(ctx, prompt, "Host", "", nonempty); err != nil {
		return env, err
	}

	port, err := askSetting(ctx, prompt, "Port", strconv.Itoa(iron.DefaultEnv.Port), validPort)
	if err != nil {
		return env, err
	}

	env.Port, err = strconv.Atoi(port)
	if err != nil {
		return env, err
	}

	if env.Username, err = askSetting(ctx, prompt, "Username", username, nonempty); err != nil {
		return env, err
	}

	if env.Zone, err = askSetting(ctx, prompt, "Zone", "", nonempty); err != nil {
		return env, err
	}

	env.AuthScheme, err = askSetting(ctx, prompt, "Authentication scheme (native, pam_password, pam_interactive)", setupNative, func(value string) bool {
		return value == setupNative || value == "pam_password" || value == "pam_interactive"
	})
	if err != nil {
		return env, err
	}

	env.ClientServerNegotiation = iron.DefaultEnv.ClientServerNegotiation
	env.ClientServerNegotiationPolicy = iron.ClientServerRequireTLS

	if env.AuthScheme == setupNative {
		tls, err := askSetting(ctx, prompt, "Enable TLS (yes/no)", "yes", func(value string) bool {
			return value == "yes" || value == "no" || value == "y" || value == "n"
		})
		if err != nil {
			return env, err
		}

		if tls == "no" || tls == "n" {
			env.ClientServerNegotiationPolicy = iron.ClientServerRefuseTLS
		}
	}

	if env.ClientServerNegotiationPolicy == iron.ClientServerRequireTLS {
		setTLSDefaults(&env)
	}

	return env, nil
}

func setTLSDefaults(env *iron.Env) {
	env.EncryptionAlgorithm = iron.DefaultEnv.EncryptionAlgorithm
	env.EncryptionKeySize = iron.DefaultEnv.EncryptionKeySize
	env.EncryptionNumHashRounds = iron.DefaultEnv.EncryptionNumHashRounds
	env.EncryptionSaltSize = iron.DefaultEnv.EncryptionSaltSize
	env.SSLVerifyServer = iron.DefaultEnv.SSLVerifyServer
}

func nonempty(value string) bool { return value != "" }

func validPort(value string) bool {
	port, err := strconv.Atoi(value)

	return err == nil && port > 0 && port <= 65535
}

func askSetting(ctx context.Context, prompt iron.Prompt, label, defaultValue string, valid func(string) bool) (string, error) {
	message := label
	if defaultValue != "" {
		message += " [" + defaultValue + "]"
	}

	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}

		value, err := prompt.Ask(message)
		if err != nil {
			return "", err
		}

		value = strings.TrimSpace(value)
		if value == "" {
			value = defaultValue
		}

		if valid(value) {
			return value, nil
		}

		if err := prompt.Print("Invalid value for " + label + "; please try again."); err != nil {
			return "", err
		}
	}
}

func writeNewEnvironment(path string, env iron.Env) error {
	data, err := json.MarshalIndent(env, "", "  ") //nolint:gosec // Setup never collects or sets a password.
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { //nolint:gosec // Path is the same selected configuration path used by FileLoader.
		return err
	}

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // Only create the selected configuration path.
	if err != nil {
		return err
	}

	_, writeErr := file.Write(append(data, '\n'))

	err = errors.Join(writeErr, file.Close())
	if err != nil {
		return errors.Join(err, os.Remove(path)) //nolint:gosec // Remove only the file just created.
	}

	return nil
}
