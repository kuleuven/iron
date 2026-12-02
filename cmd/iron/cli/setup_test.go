package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kuleuven/iron"
	"github.com/spf13/cobra"
)

type setupPrompt struct {
	answers  []string
	asked    []string
	messages []string
	onAsk    func(int)
}

func (p *setupPrompt) Print(message string) error {
	p.messages = append(p.messages, message)

	return nil
}

func (p *setupPrompt) Ask(message string) (string, error) {
	p.asked = append(p.asked, message)
	if p.onAsk != nil {
		p.onAsk(len(p.asked))
	}

	if len(p.answers) == 0 {
		return "", io.EOF
	}

	answer := p.answers[0]
	p.answers = p.answers[1:]

	return answer, nil
}

func (p *setupPrompt) Password(message string) (string, error) {
	return p.Ask(message)
}

type interactiveSetupTestCase struct {
	name       string
	answers    []string
	scheme     string
	policy     string
	user       string
	port       int
	questions  int
	rejections int
}

func TestFileLoaderInteractiveSetup(t *testing.T) {
	current, err := user.Current()
	if err != nil || current.Username == "" {
		t.Skip("current OS user unavailable")
	}

	tests := []interactiveSetupTestCase{
		{"defaults", []string{testExampleHost, "", "", testTempZone, "", ""}, setupNative, iron.ClientServerRequireTLS, current.Username, 1247, 6, 0},
		{"native without TLS", []string{testExampleHost, "4444", testAlice, testTempZone, setupNative, "no"}, setupNative, iron.ClientServerRefuseTLS, testAlice, 4444, 6, 0},
		{"PAM password", []string{testExampleHost, "1247", testAlice, testTempZone, "pam_password"}, "pam_password", iron.ClientServerRequireTLS, testAlice, 1247, 5, 0},
		{"PAM interactive", []string{testExampleHost, "1247", testAlice, testTempZone, testPamInteractive}, testPamInteractive, iron.ClientServerRequireTLS, testAlice, 1247, 5, 0},
		{"invalid values", []string{"", testExampleHost, "0", "65536", "abc", "1247", testAlice, "", testTempZone, "bad", setupNative, "maybe", "yes"}, setupNative, iron.ClientServerRequireTLS, testAlice, 1247, 13, 7},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testInteractiveSetupCase(t, tt)
		})
	}
}

func testInteractiveSetupCase(t *testing.T, tt interactiveSetupTestCase) {
	t.Setenv(SOCKSProxyEnv, "")

	path := filepath.Join(t.TempDir(), ".irods", "irods_environment.json")
	prompt := &setupPrompt{answers: tt.answers}
	app := &App{Prompt: prompt}
	ctx := context.WithValue(t.Context(), appKey, app)

	env, dial, err := FileLoader(path)(ctx, defaultEnvironment)
	if err != nil {
		t.Fatal(err)
	}

	assertInteractiveSetupEnvironment(t, env, tt)

	if dial == nil || env.PersistentState == nil {
		t.Fatal("expected dialer and file-backed persistent state")
	}

	assertInteractiveSetupPrompts(t, prompt, tt)
	assertInteractiveSetupFile(t, path, tt)
}

func assertInteractiveSetupEnvironment(t *testing.T, env iron.Env, tt interactiveSetupTestCase) {
	t.Helper()

	if env.Host != testExampleHost || env.Port != tt.port || env.Username != tt.user || env.Zone != testTempZone ||
		env.AuthScheme != tt.scheme || env.ClientServerNegotiationPolicy != tt.policy ||
		env.ClientServerNegotiation != iron.DefaultEnv.ClientServerNegotiation {
		t.Fatalf("unexpected environment: %+v", env)
	}
}

func assertInteractiveSetupPrompts(t *testing.T, prompt *setupPrompt, tt interactiveSetupTestCase) {
	t.Helper()

	if len(prompt.asked) != tt.questions || len(prompt.messages) != tt.rejections+1 {
		t.Fatalf("unexpected prompts: questions %v, messages %v", prompt.asked, prompt.messages)
	}
}

func assertInteractiveSetupFile(t *testing.T, path string, tt interactiveSetupTestCase) {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("configuration permissions = %o", info.Mode().Perm())
	}

	var saved iron.Env

	if err := saved.LoadFromFile(path); err != nil {
		t.Fatal(err)
	}

	if saved.AuthScheme != tt.scheme || saved.ClientServerNegotiationPolicy != tt.policy || saved.Password != "" {
		t.Fatalf("unexpected saved environment: %+v", saved)
	}

	expectedTLS := iron.Env{}
	if tt.policy == iron.ClientServerRequireTLS {
		expectedTLS = iron.DefaultEnv
	}

	if !matchesTLSSettings(saved, expectedTLS) {
		t.Fatalf("unexpected TLS settings in saved environment: %+v", saved)
	}
}

func matchesTLSSettings(actual, expected iron.Env) bool {
	return actual.EncryptionAlgorithm == expected.EncryptionAlgorithm &&
		actual.EncryptionKeySize == expected.EncryptionKeySize &&
		actual.EncryptionNumHashRounds == expected.EncryptionNumHashRounds &&
		actual.EncryptionSaltSize == expected.EncryptionSaltSize &&
		actual.SSLVerifyServer == expected.SSLVerifyServer
}

func TestFileLoaderSetupFailures(t *testing.T) {
	t.Setenv(SOCKSProxyEnv, "")

	tests := []struct {
		name string
		run  func(*testing.T)
	}{
		{"cancelled prompt", testCancelledSetupPrompt},
		{"cancelled context", testCancelledSetupContext},
		{"non-interactive takes precedence over prompt", testNonInteractiveSetup},
		{"concurrent creation is not overwritten", testConcurrentSetupCreation},
	}

	for _, tt := range tests {
		t.Run(tt.name, tt.run)
	}
}

func testCancelledSetupPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env.json")
	ctx := context.WithValue(t.Context(), appKey, &App{Prompt: &setupPrompt{answers: []string{testExampleHost}}})
	_, _, err := FileLoader(path)(ctx, defaultEnvironment)

	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}

	assertSetupFileDoesNotExist(t, path, "incomplete setup created a file")
}

func testCancelledSetupContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env.json")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	ctx = context.WithValue(ctx, appKey, &App{Prompt: &setupPrompt{}})
	_, _, err := FileLoader(path)(ctx, defaultEnvironment)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}

	assertSetupFileDoesNotExist(t, path, "cancelled setup created a file")
}

func testNonInteractiveSetup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env.json")
	prompt := &setupPrompt{}
	app := &App{Prompt: prompt, NonInteractive: true}
	ctx := context.WithValue(t.Context(), appKey, app)
	_, _, err := FileLoader(path)(ctx, defaultEnvironment)

	if !errors.Is(err, errSetupFailed) || !strings.Contains(err.Error(), "disabled") || len(prompt.asked) != 0 {
		t.Fatalf("expected non-interactive error without prompts, got %v", err)
	}
}

func testConcurrentSetupCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env.json")
	prompt := &setupPrompt{answers: []string{testExampleHost, "1247", testAlice, testTempZone, setupNative, "yes"}}
	prompt.onAsk = func(n int) {
		if n == 6 {
			if err := os.WriteFile(path, []byte("existing"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx := context.WithValue(t.Context(), appKey, &App{Prompt: prompt})
	_, _, err := FileLoader(path)(ctx, defaultEnvironment)

	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected existing file error, got %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil || string(data) != "existing" {
		t.Fatalf("existing file changed: %q, %v", data, err)
	}
}

func assertSetupFileDoesNotExist(t *testing.T, path, message string) {
	t.Helper()

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s: %v", message, err)
	}
}

func TestFileLoaderWithoutTerminal(t *testing.T) {
	if os.Getenv("IRON_TEST_NO_TERMINAL") == "1" {
		path := filepath.Join(t.TempDir(), "env.json")
		_, _, err := FileLoader(path)(t.Context(), defaultEnvironment)

		if !errors.Is(err, errSetupFailed) || !strings.Contains(err.Error(), "stdin is not a terminal") {
			t.Fatalf("expected terminal error, got %v", err)
		}

		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestFileLoaderWithoutTerminal$")

	cmd.Env = append(os.Environ(), "IRON_TEST_NO_TERMINAL=1", SOCKSProxyEnv+"=")
	cmd.Stdin = strings.NewReader("")

	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("non-terminal subprocess failed: %v\n%s", err, output)
	}
}

func TestFileLoaderSetupPathsAndExistingFiles(t *testing.T) {
	t.Setenv(SOCKSProxyEnv, "")

	base := filepath.Join(t.TempDir(), ".irods", "irods_environment.json")
	prompt := &setupPrompt{answers: []string{testExampleHost, "1247", testAlice, testTempZone, testPamInteractive}}
	ctx := context.WithValue(t.Context(), appKey, &App{Prompt: prompt})
	loader := FileLoader(base)

	if _, _, err := loader(ctx, testProduction); err != nil {
		t.Fatal(err)
	}

	selected := RewriteConfigFileForEnvironment(base, testProduction)
	if _, err := os.Stat(selected); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(base); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected base file: %v", err)
	}

	runtimePath := fmt.Sprintf("%s.%d", selected, os.Getppid())
	if err := os.WriteFile(runtimePath, []byte(`{"irods_host":"runtime","irods_port":1247,"irods_user_name":"alice","irods_zone_name":"tempZone"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	prompt.answers = nil
	env, _, err := loader(ctx, testProduction)

	if err != nil || env.Host != "runtime" || len(prompt.asked) != 5 {
		t.Fatalf("runtime file not used without prompting: %+v, %v", env, err)
	}

	if err := os.WriteFile(runtimePath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, err = loader(ctx, testProduction)
	if err == nil || !strings.Contains(err.Error(), "invalid JSON") || len(prompt.asked) != 5 {
		t.Fatalf("expected malformed file error without prompts, got %v", err)
	}
}

func TestSetupSuppressedForCompletionAndShellNonInteractive(t *testing.T) {
	t.Setenv(SOCKSProxyEnv, "")

	path := filepath.Join(t.TempDir(), "env.json")
	prompt := &setupPrompt{answers: []string{testExampleHost}}
	app := New(t.Context(), WithLoader(FileLoader(path)))
	app.Prompt = prompt
	loader := app.loader
	app.loader = func(ctx context.Context, environment string) (iron.Env, iron.DialFunc, error) {
		return loader(context.WithValue(ctx, appKey, app), environment)
	}
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	app.completeArgument(cmd, nil, "", Path)

	if len(prompt.asked) != 0 {
		t.Fatal("completion prompted for setup")
	}

	app.NonInteractive = true
	app.configurator = func(context.Context, string, []string) error { return nil }

	if err := app.PreRunShell(cmd, nil); !errors.Is(err, errSetupFailed) {
		t.Fatalf("expected non-interactive shell to fail, got %v", err)
	}
}

func TestAuthConfiguratorCreatesFileBeforeLoader(t *testing.T) {
	t.Setenv(SOCKSProxyEnv, "")

	path := filepath.Join(t.TempDir(), ".irods", "env.json")
	prompt := &setupPrompt{}
	expected := errors.New("stop after loading")
	app := New(t.Context(), WithConfigurator(ConfigurationTemplate(path, iron.Env{}), []string{"user", "zone", "host"}))
	app.Prompt = prompt
	app.loader = func(ctx context.Context, environment string) (iron.Env, iron.DialFunc, error) {
		env, _, err := FileLoader(path)(ctx, environment)
		if err != nil {
			return env, nil, err
		}

		return env, nil, expected
	}
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())

	err := app.PreRunAuthConfigurator(cmd, []string{testAlice, testTempZone, testExampleHost})
	if !errors.Is(err, expected) || len(prompt.asked) != 0 {
		t.Fatalf("expected existing configurator without setup prompt, got %v", err)
	}
}
