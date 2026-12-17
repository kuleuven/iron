package shell

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/elk-language/go-prompt"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestNew(t *testing.T) {
	root := &cobra.Command{
		Use: "testcli",
	}

	shellCmd := New(root)

	if shellCmd.Use != shellCommandName {
		t.Errorf("Expected shell command Use to be '%s', got '%s'", shellCommandName, shellCmd.Use)
	}

	if shellCmd.Short != "Start an interactive shell." {
		t.Errorf("Expected shell command Short to be 'Start an interactive shell.', got '%s'", shellCmd.Short)
	}

	if shellCmd.Run == nil {
		t.Error("Expected shell command to have a Run function")
	}
}

func TestEditCommandTree(t *testing.T) {
	root := &cobra.Command{
		Use: "testcli",
	}

	// Add a completion command to test hiding
	completionCmd := &cobra.Command{
		Use: "completion",
	}
	root.AddCommand(completionCmd)

	shell := &cobraShell{
		root:  root,
		cache: make(map[string][]prompt.Suggest),
	}

	shellCmd := &cobra.Command{
		Use: shellCommandName,
	}
	root.AddCommand(shellCmd)

	shell.editCommandTree(shellCmd)

	// Check that shell command was removed
	found := false

	for _, cmd := range root.Commands() {
		if cmd.Use == shellCommandName {
			found = true
			break
		}
	}

	if found {
		t.Error("Expected shell command to be removed from root")
	}

	// Check that completion command is hidden
	if !completionCmd.Hidden {
		t.Error("Expected completion command to be hidden")
	}

	// Check that exit command was added
	exitFound := false

	for _, cmd := range root.Commands() {
		if cmd.Use == "exit" {
			exitFound = true
			break
		}
	}

	if !exitFound {
		t.Error("Expected exit command to be added")
	}
}

func TestBuildCompletionArgs(t *testing.T) {
	tests := []struct {
		input    string
		expected []string
	}{
		{
			input:    "command arg1",
			expected: []string{completionCommandName, testCommand, testArg1},
		},
		{
			input:    "command arg1 ",
			expected: []string{completionCommandName, testCommand, testArg1, ""},
		},
		{
			input:    "",
			expected: []string{completionCommandName, ""},
		},
		{
			input:    "single",
			expected: []string{completionCommandName, "single"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result, err := buildCompletionArgs(tt.input)
			if err != nil {
				t.Errorf("Unexpected error: %v", err)
			}

			if !reflect.DeepEqual(result, tt.expected) {
				t.Errorf("Expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func TestBuildCompletionArgsWithQuotes(t *testing.T) {
	input := `command "arg with spaces"`

	result, err := buildCompletionArgs(input)
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	expected := []string{"__complete", testCommand, "arg with spaces"}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("Expected %v, got %v", expected, result)
	}
}

func TestBuildCompletionArgsUnterminatedQuote(t *testing.T) {
	tests := []struct {
		input    string
		expected []string
	}{
		{
			// Double quote still open while typing a path with a space.
			input:    `command "arg with`,
			expected: []string{completionCommandName, testCommand, "arg with"},
		},
		{
			// Single quote still open.
			input:    `command 'arg with`,
			expected: []string{completionCommandName, testCommand, "arg with"},
		},
		{
			// A Windows path is completed without mangling its backslashes.
			input:    `command C:\Use`,
			expected: []string{completionCommandName, testCommand, `C:\Use`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result, err := buildCompletionArgs(tt.input)
			if err != nil {
				t.Fatalf("Unexpected error: %v", err)
			}

			if !reflect.DeepEqual(result, tt.expected) {
				t.Errorf("Expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func TestStartOfCurrentToken(t *testing.T) {
	tests := []struct {
		input    string
		expected int
	}{
		{"", 0},
		{"get", 0},
		{"get ", 4},
		{"get foo", 4},
		{`get "my file`, 4},
		{`get "my file"`, 4},
		{`get foo "my file`, 8},
		{`get 'my file`, 4},
		// A bare backslash no longer escapes the following space, so the space
		// still starts a new token.
		{`get my\ file`, 8},
		// Backslashes inside a Windows path are literal and do not split it.
		{`get C:\new\file`, 4},
		{`get "C:\Program Files\app"`, 4},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got := startOfCurrentToken(tt.input); got != tt.expected {
				t.Errorf("startOfCurrentToken(%q) = %d, want %d", tt.input, got, tt.expected)
			}
		})
	}
}

func TestUnquoteToken(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"", ""},
		{"foo", "foo"},
		{`"my file`, testMyFile},
		{`"my file"`, testMyFile},
		{`'my file'`, testMyFile},
		// A bare backslash is kept verbatim unless it escapes a special char.
		{`my\ file`, `my\ file`},
		{`"a\"b"`, `a"b`},
		// Windows paths survive unescaping unchanged.
		{`C:\new`, `C:\new`},
		{`C:\Users\me`, `C:\Users\me`},
		{`a\$b`, `a$b`},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got := unquoteToken(tt.input); got != tt.expected {
				t.Errorf("unquoteToken(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestEscapeSuggestions(t *testing.T) {
	input := []prompt.Suggest{
		{Text: "plainword", Description: "desc-plain"},
		{Text: "spaced name.txt", Description: "desc-spaced"},
	}

	result := escapeSuggestions(input)

	expected := []prompt.Suggest{
		{Text: "plainword", Description: "desc-plain"},
		{Text: `"spaced name.txt"`, Description: "desc-spaced"},
	}

	if !reflect.DeepEqual(result, expected) {
		t.Errorf("Expected %v, got %v", expected, result)
	}
}

func TestParseSuggestions(t *testing.T) {
	output := "suggestion1\tdescription1\nsuggestion2\tdescription2\nCompletion ended with directive: ShellCompDirectiveNoFileComp\n"

	suggestions := parseSuggestions(output)

	expected := []prompt.Suggest{
		{Text: "suggestion1", Description: "description1"},
		{Text: "suggestion2", Description: "description2"},
	}

	if !reflect.DeepEqual(suggestions, expected) {
		t.Errorf("Expected %v, got %v", expected, suggestions)
	}
}

func TestParseSuggestionsWithFlags(t *testing.T) {
	output := "--flag1\tFlag description\ncommand1\tCommand description\n-f\tShort flag\nCompletion ended\n"

	suggestions := parseSuggestions(output)

	// Should filter out shorthand flags and sort flags after commands
	expected := []prompt.Suggest{
		{Text: "command1", Description: "Command description"},
		{Text: "--flag1", Description: "Flag description"},
	}

	if !reflect.DeepEqual(suggestions, expected) {
		t.Errorf("Expected %v, got %v", expected, suggestions)
	}
}

func TestParseSuggestionsEmpty(t *testing.T) {
	output := ""
	suggestions := parseSuggestions(output)

	if suggestions != nil {
		t.Errorf("Expected nil suggestions for empty output, got %v", suggestions)
	}
}

func TestParseSuggestionsInsufficientLines(t *testing.T) {
	output := "single line"
	suggestions := parseSuggestions(output)

	if suggestions != nil {
		t.Errorf("Expected nil suggestions for single line output, got %v", suggestions)
	}
}

func TestEscapeSpecialCharacters(t *testing.T) { //nolint:funlen
	tests := []struct {
		input    string
		expected string
	}{
		{
			input:    "simple",
			expected: "simple",
		},
		{
			input:    "with space",
			expected: `"with space"`,
		},
		{
			input:    "with$dollar",
			expected: `with\$dollar`,
		},
		{
			input:    `with\backslash`,
			expected: `with\backslash`,
		},
		{
			// A Windows path keeps single separators.
			input:    `C:\Users\me\file.txt`,
			expected: `C:\Users\me\file.txt`,
		},
		{
			// A Windows path with a space is quoted, separators stay single.
			input:    `C:\Program Files\app`,
			expected: `"C:\Program Files\app"`,
		},
		{
			// A backslash before an escapable character is still escaped.
			input:    `a\$b`,
			expected: `a\\\$b`,
		},
		{
			// A trailing separator inside a quoted value is doubled so it does
			// not escape the closing quote.
			input:    `C:\Program Files\`,
			expected: `"C:\Program Files\\"`,
		},
		{
			input:    `with"quote`,
			expected: `with\"quote`,
		},
		{
			input:    "with`backtick",
			expected: "with\\`backtick",
		},
		{
			input:    "with!exclamation",
			expected: `with\!exclamation`,
		},
		{
			input:    "with&ampersand",
			expected: `"with&ampersand"`,
		},
		{
			input:    "with*asterisk",
			expected: `"with*asterisk"`,
		},
		{
			input:    "with;semicolon",
			expected: `"with;semicolon"`,
		},
		{
			input:    "with<less",
			expected: `"with<less"`,
		},
		{
			input:    "with>greater",
			expected: `"with>greater"`,
		},
		{
			input:    "with?question",
			expected: `"with?question"`,
		},
		{
			input:    "with[bracket",
			expected: `"with[bracket"`,
		},
		{
			input:    "with]bracket",
			expected: `"with]bracket"`,
		},
		{
			input:    "with|pipe",
			expected: `"with|pipe"`,
		},
		{
			input:    "with~tilde",
			expected: `"with~tilde"`,
		},
		{
			input:    "with#hash",
			expected: `"with#hash"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result := escapeSpecialCharacters(tt.input)
			if result != tt.expected {
				t.Errorf("Expected '%s', got '%s'", tt.expected, result)
			}
		})
	}
}

func TestIsFlag(t *testing.T) {
	tests := []struct {
		input    string
		expected bool
	}{
		{testFlag, true},
		{"-f", true},
		{testCommand, false},
		{"", false},
		{"-", true},
		{"--", true},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result := isFlag(tt.input)
			if result != tt.expected {
				t.Errorf("Expected %t for '%s', got %t", tt.expected, tt.input, result)
			}
		})
	}
}

func TestIsShorthandFlag(t *testing.T) {
	tests := []struct {
		input    string
		expected bool
	}{
		{"-f", true},
		{testFlag, false},
		{testCommand, false},
		{"", false},
		{"-", true},
		{"--", false},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result := isShorthandFlag(tt.input)
			if result != tt.expected {
				t.Errorf("Expected %t for '%s', got %t", tt.expected, tt.input, result)
			}
		})
	}
}

func TestExecute(t *testing.T) {
	// Create a test command
	var executed bool

	var receivedArgs []string

	testCmd := &cobra.Command{
		Use: testStr,
		Run: func(cmd *cobra.Command, args []string) {
			executed = true
			receivedArgs = args
		},
	}

	root := &cobra.Command{Use: testRoot}
	root.AddCommand(testCmd)

	args := []string{testStr, testArg1, testArg2}

	err := execute(root, args)
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if !executed {
		t.Error("Expected command to be executed")
	}

	expectedArgs := []string{testArg1, testArg2}
	if !reflect.DeepEqual(receivedArgs, expectedArgs) {
		t.Errorf("Expected args %v, got %v", expectedArgs, receivedArgs)
	}
}

func TestExecuteWithFlags(t *testing.T) {
	var flagValue string

	var executed bool

	testCmd := &cobra.Command{
		Use: testStr,
		Run: func(cmd *cobra.Command, args []string) {
			executed = true
		},
	}
	testCmd.Flags().StringVar(&flagValue, "flag", "default", "test flag")

	root := &cobra.Command{Use: testRoot}
	root.AddCommand(testCmd)

	// First execution with flag value
	args := []string{testStr, testFlag, "value1"}

	err := execute(root, args)
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if !executed {
		t.Error("Expected command to be executed")
	}

	if flagValue != "value1" {
		t.Errorf("Expected flag value 'value1', got '%s'", flagValue)
	}

	// Second execution should reset flag to default
	executed = false
	args = []string{testStr}

	err = execute(root, args)
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if !executed {
		t.Error("Expected command to be executed")
	}

	if flagValue != testDefault {
		t.Errorf("Expected flag value to be reset to '%s', got '%s'", testDefault, flagValue)
	}
}

func TestReadCommandOutput(t *testing.T) {
	testCmd := &cobra.Command{
		Use: testStr,
		Run: func(cmd *cobra.Command, args []string) {
			cmd.Print("test output")
		},
	}

	root := &cobra.Command{Use: testRoot}
	root.AddCommand(testCmd)

	output, err := readCommandOutput(root, []string{testStr})
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if output != "test output" {
		t.Errorf("Expected 'test output', got '%s'", output)
	}
}

func TestCobraShellCompleter(t *testing.T) {
	// Create a simple command structure for testing
	root := &cobra.Command{Use: testRoot}

	subCmd := &cobra.Command{
		Use: "subcmd",
		Run: func(cmd *cobra.Command, args []string) {},
	}
	subCmd.Flags().String("flag", "", "test flag")
	root.AddCommand(subCmd)

	shell := &cobraShell{
		root:  root,
		cache: make(map[string][]prompt.Suggest),
	}

	// Test empty line
	doc := prompt.Document{Text: ""}

	suggestions, _, _ := shell.completer(doc)
	if suggestions != nil {
		t.Errorf("Expected nil suggestions for empty line, got %v", suggestions)
	}

	// Note: Testing actual completion requires the cobra completion system to be working,
	// which is complex to set up in unit tests. This test verifies the basic structure.
}

func TestIsComment(t *testing.T) {
	tests := []struct {
		input    string
		expected bool
	}{
		{"#", true},
		{"# comment", true},
		{" #", true},
		{"\t#", true},
		{" \t # comment", true},
		{"", false},
		{"command", false},
		{"command #comment", false},
		{"get foo", false},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result := isComment(tt.input)
			if result != tt.expected {
				t.Errorf("isComment(%q) = %v, want %v", tt.input, result, tt.expected)
			}
		})
	}
}

func TestCobraShellCompleterWithComment(t *testing.T) {
	// Create a simple command structure for testing
	root := &cobra.Command{Use: testRoot}
	root.AddCommand(&cobra.Command{Use: "subcmd"})

	shell := &cobraShell{
		root:  root,
		cache: make(map[string][]prompt.Suggest),
	}

	// Test that comments don't generate suggestions, including with leading whitespace
	tests := []struct {
		input string
	}{
		{"#"},
		{"# some text"},
		{"# some hel"},
		{" #"},
		{" # some text"},
		{"\t#"},
		{"\t# some text"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			doc := prompt.Document{Text: tt.input}
			suggestions, _, _ := shell.completer(doc)

			if len(suggestions) > 0 {
				t.Errorf("Expected nil or empty suggestions for comment %q, got %v", tt.input, suggestions)
			}
		})
	}
}

func TestCobraShellExecutor(t *testing.T) {
	var executed bool

	var receivedArgs []string

	testCmd := &cobra.Command{
		Use: testStr,
		Run: func(cmd *cobra.Command, args []string) {
			executed = true
			receivedArgs = args
		},
	}

	root := &cobra.Command{Use: testRoot}
	root.AddCommand(testCmd)

	shell := &cobraShell{
		root:  root,
		cache: make(map[string][]prompt.Suggest),
	}

	shell.executor("test arg1 arg2")

	if !executed {
		t.Error("Expected command to be executed")
	}

	expectedArgs := []string{testArg1, testArg2}
	if !reflect.DeepEqual(receivedArgs, expectedArgs) {
		t.Errorf("Expected args %v, got %v", expectedArgs, receivedArgs)
	}
}

func TestCobraShellExecutorInvalidCommand(t *testing.T) {
	// Capture output to avoid printing to stdout during tests
	var buf bytes.Buffer

	root := &cobra.Command{Use: testRoot}
	root.SetOut(&buf)
	root.SetErr(&buf)

	shell := &cobraShell{
		root:  root,
		cache: make(map[string][]prompt.Suggest),
	}

	// This should not panic, even with invalid input
	shell.executor("invalid command")

	// The command should handle the error gracefully
	// (exact behavior depends on cobra's error handling)
}

func TestInitDefaultHelpFlag(t *testing.T) {
	root := &cobra.Command{Use: testRoot}
	subCmd := &cobra.Command{Use: "sub"}
	root.AddCommand(subCmd)

	initDefaultHelpFlag(root)

	// Check that help flag exists on root
	helpFlag := root.Flags().Lookup("help")
	if helpFlag == nil {
		t.Error("Expected help flag to be initialized on root command")
	}

	// Check that help flag exists on subcommand
	helpFlag = subCmd.Flags().Lookup("help")
	if helpFlag == nil {
		t.Error("Expected help flag to be initialized on subcommand")
	}
}

func TestExplode(t *testing.T) {
	if got := explode("[]"); len(got) != 0 {
		t.Errorf("explode([]) = %v, want empty", got)
	}

	if got := explode("[a,b]"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("explode([a,b]) = %v", got)
	}
}

func TestRepeatedSliceFlags(t *testing.T) {
	cmd := &cobra.Command{Use: testStr, RunE: func(*cobra.Command, []string) error { return nil }}

	var values []string

	cmd.Flags().StringSliceVar(&values, "include", []string{"default"}, "")

	root := &cobra.Command{Use: "root"}
	root.AddCommand(cmd)

	for range 2 {
		ResetArgs(root, []string{testStr})

		if err := execute(root, []string{testStr, "--include", "a", "--include", "b"}); err != nil {
			t.Fatal(err)
		}

		if !reflect.DeepEqual(values, []string{"a", "b"}) {
			t.Fatalf("got %v, want [a b]", values)
		}
	}

	ResetArgs(root, []string{"test"})

	if err := execute(root, []string{"test"}); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(values, []string{"default"}) {
		t.Fatalf("got %v, want [default]", values)
	}

	var _ pflag.Value = &overrideChangedSliceValue{}
}
