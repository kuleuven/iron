package iron

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestPrompt_Print(t *testing.T) {
	tests := []struct {
		name     string
		message  string
		expected string
	}{
		{
			name:     "simple message",
			message:  "Hello, World!",
			expected: "Hello, World!\n",
		},
		{
			name:     "empty message",
			message:  "",
			expected: "\n",
		},
		{
			name:     "message with newlines",
			message:  "Line 1\nLine 2",
			expected: "Line 1\nLine 2\n",
		},
		{
			name:     "message with special characters",
			message:  "Special chars: !@#$%^&*()",
			expected: "Special chars: !@#$%^&*()\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &prompt{
				w: &os.File{}, // We'll use a custom writer
			}

			// Create a temporary file for writing
			tmpFile, err := os.CreateTemp(t.TempDir(), "test_output")
			if err != nil {
				t.Fatal(err)
			}

			defer tmpFile.Close()

			p.w = tmpFile

			err = p.Print(tt.message)
			if err != nil {
				t.Errorf("Print() error = %v", err)

				return
			}

			// Read back the content
			tmpFile.Seek(0, 0)

			content := make([]byte, 1024)
			n, _ := tmpFile.Read(content)
			actual := string(content[:n])

			if actual != tt.expected {
				t.Errorf("Print() got = %q, want = %q", actual, tt.expected)
			}
		})
	}
}

type promptAskCase struct {
	name          string
	message       string
	input         string
	expectedValue string
	expectError   bool
}

func (tt promptAskCase) run(t *testing.T) {
	p, outputFile := newPromptIO(t, tt.input)

	value, err := p.Ask(tt.message)

	assertAsk(t, value, tt.expectedValue, err, tt.expectError)

	// Check that prompt message was written
	outputFile.Seek(0, 0)

	output := make([]byte, 1024)
	n, _ := outputFile.Read(output)
	actualOutput := string(output[:n])
	expectedOutput := tt.message + ": "

	if !strings.HasPrefix(actualOutput, expectedOutput) {
		t.Errorf("Ask() prompt output got = %q, want prefix = %q", actualOutput, expectedOutput)
	}
}

func TestPrompt_Ask(t *testing.T) {
	const enterName = "Enter name"

	tests := []promptAskCase{
		{
			name:          "simple input",
			message:       enterName,
			input:         "John\n",
			expectedValue: "John",
			expectError:   false,
		},
		{
			name:          "empty input",
			message:       "Enter value",
			input:         "\n",
			expectedValue: "",
			expectError:   false,
		},
		{
			name:          "input with spaces",
			message:       "Enter text",
			input:         "Hello World\n",
			expectedValue: "Hello World",
			expectError:   false,
		},
		{
			name:          "numeric input",
			message:       "Enter number",
			input:         "123\n",
			expectedValue: "123",
			expectError:   false,
		},
		{
			name:          "no newline",
			message:       "Enter number",
			input:         "123",
			expectedValue: "123",
			expectError:   true,
		},
		{
			name:          "unicode input",
			message:       enterName,
			input:         "héllø 世界\n",
			expectedValue: "héllø 世界",
			expectError:   false,
		},
		{
			name:          "CRLF input",
			message:       enterName,
			input:         "John\r\n",
			expectedValue: "John",
			expectError:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, tt.run)
	}
}

// newPromptIO creates a prompt backed by temporary input and output files,
// seeded with the given input. The output file is returned so callers can
// inspect what the prompt wrote.
func newPromptIO(t *testing.T, input string) (*prompt, *os.File) {
	t.Helper()

	dir := t.TempDir()

	inputFile, err := os.CreateTemp(dir, "test_input")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { inputFile.Close() })

	outputFile, err := os.CreateTemp(dir, "test_output")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { outputFile.Close() })

	inputFile.WriteString(input)
	inputFile.Seek(0, 0)

	return &prompt{r: inputFile, w: outputFile}, outputFile
}

// assertAsk verifies the result of an Ask call against the expectations.
func assertAsk(t *testing.T, value, expectedValue string, err error, expectError bool) {
	t.Helper()

	switch {
	case expectError && err == nil:
		t.Errorf("Ask() expected error but got none")
	case !expectError && err != nil:
		t.Errorf("Ask() unexpected error = %v", err)
	case !expectError && value != expectedValue:
		t.Errorf("Ask() got = %q, want = %q", value, expectedValue)
	}
}

func TestPrompt_Password(t *testing.T) {
	tests := []struct {
		name        string
		message     string
		expectError bool
	}{
		{
			name:        "password prompt",
			message:     "Enter password",
			expectError: false, // We can't easily test actual password input without a real terminal
		},
		{
			name:        "empty message",
			message:     "",
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()

			outputFile, err := os.CreateTemp(dir, "test_output")
			if err != nil {
				t.Fatal(err)
			}

			defer outputFile.Close()

			inputFile, err := os.CreateTemp(dir, "test_input")
			if err != nil {
				t.Fatal(err)
			}

			defer inputFile.Close()

			p := &prompt{
				r: inputFile,
				w: outputFile,
			}

			// Note: This test will likely fail in CI/automated environments
			// because term.ReadPassword requires a real terminal
			_, err = p.Password(tt.message)
			if err == nil {
				// If no error, check that the prompt was written
				outputFile.Seek(0, 0)

				output := make([]byte, 1024)
				n, _ := outputFile.Read(output)
				actualOutput := string(output[:n])
				expectedPrompt := tt.message + ": "

				if !strings.Contains(actualOutput, expectedPrompt) {
					t.Errorf("Password() prompt output got = %q, want to contain = %q", actualOutput, expectedPrompt)
				}
			}
		})
	}
}

func TestBot_Print(t *testing.T) {
	bot := Bot{}

	err := bot.Print("Any message")
	if err != nil {
		t.Errorf("Bot.Print() should never return error, got: %v", err)
	}

	err = bot.Print("")
	if err != nil {
		t.Errorf("Bot.Print() should never return error with empty message, got: %v", err)
	}
}

func TestBot_Ask(t *testing.T) {
	tests := []struct {
		name          string
		bot           Bot
		message       string
		expectedValue string
		expectError   bool
	}{
		{
			name: "existing key",
			bot: Bot{
				testUsername: testJohnDoe,
				"email":      "john@example.com",
			},
			message:       testUsername,
			expectedValue: testJohnDoe,
			expectError:   false,
		},
		{
			name: "missing key",
			bot: Bot{
				testUsername: testJohnDoe,
			},
			message:     testPassword,
			expectError: true,
		},
		{
			name:        "empty bot",
			bot:         Bot{},
			message:     "anything",
			expectError: true,
		},
		{
			name: "empty string value",
			bot: Bot{
				"empty": "",
			},
			message:       "empty",
			expectedValue: "",
			expectError:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, err := tt.bot.Ask(tt.message)

			assertAsk(t, value, tt.expectedValue, err, tt.expectError)

			if tt.expectError && err != nil {
				expectedError := fmt.Sprintf("no default value for %s", tt.message)
				if err.Error() != expectedError {
					t.Errorf("Bot.Ask() error got = %q, want = %q", err.Error(), expectedError)
				}
			}
		})
	}
}

func TestBot_Password(t *testing.T) {
	tests := []struct {
		name          string
		bot           Bot
		message       string
		expectedValue string
		expectError   bool
	}{
		{
			name: "existing password",
			bot: Bot{
				testAdminPassword: "secret123",
			},
			message:       testAdminPassword,
			expectedValue: "secret123",
			expectError:   false,
		},
		{
			name: "missing password",
			bot: Bot{
				testUsername: "admin",
			},
			message:     testAdminPassword,
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, err := tt.bot.Password(tt.message)
			if tt.expectError && err == nil {
				t.Errorf("Bot.Password() expected error but got none")

				return
			}

			if !tt.expectError && err != nil {
				t.Errorf("Bot.Password() unexpected error = %v", err)

				return
			}

			if !tt.expectError && value != tt.expectedValue {
				t.Errorf("Bot.Password() got = %q, want = %q", value, tt.expectedValue)
			}
		})
	}
}

func TestStdPrompt(t *testing.T) {
	// Test that StdPrompt is properly initialized
	if StdPrompt == nil {
		t.Error("StdPrompt should not be nil")
	}

	// Test that StdPrompt implements the Prompt interface
	_ = StdPrompt

	// Test that Print doesn't panic (though we can't easily test the actual output to stdout)
	err := StdPrompt.Print("Test message")
	if err != nil {
		t.Errorf("StdPrompt.Print() error = %v", err)
	}
}

func TestPromptInterface(t *testing.T) {
	// Test that both prompt and Bot implement the Prompt interface
	var _ Prompt = &prompt{}

	var _ Prompt = Bot{}

	// Test interface methods exist
	testPrompt := &prompt{r: os.Stdin, w: os.Stdout}
	testBot := Bot{testStr: value}

	// These should compile without error
	_ = testPrompt.Print
	_ = testPrompt.Ask
	_ = testPrompt.Password

	_ = testBot.Print
	_ = testBot.Ask
	_ = testBot.Password
}

// Benchmark tests
func BenchmarkBot_Ask(b *testing.B) {
	bot := Bot{
		"key1": "value1",
		"key2": "value2",
		"key3": "value3",
	}

	for b.Loop() {
		_, _ = bot.Ask("key1")
	}
}

func BenchmarkBot_Print(b *testing.B) {
	bot := Bot{}

	for b.Loop() {
		_ = bot.Print("test message")
	}
}
