package iron

import (
	"bufio"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"

	"golang.org/x/term"
)

type Prompt interface {
	Print(message string) error
	Ask(message string) (string, error)
	Password(message string) (string, error)
}

var StdPrompt Prompt = &prompt{
	r: os.Stdin,
	w: os.Stdout,
}

type prompt struct {
	r, w *os.File
}

var AuthenticateURL = regexp.MustCompile(`Please authenticate at (https?://[^\s]+)`)

func (p *prompt) Print(message string) error {
	_, err := fmt.Fprintf(p.w, "%s\n", message)
	if err != nil {
		return err
	}

	// If we need to open an URL, print a newline
	if result := AuthenticateURL.FindStringSubmatch(message); len(result) > 1 {
		if err := SystemOpenBrowser(result[1]); err != nil {
			slog.Debug("could not open browser", "err", err)
		}
	}

	return nil
}

var ErrUnsupportedPlatform = errors.New("unsupported platform")

func SystemOpenBrowser(url string) error {
	switch runtime.GOOS {
	case "linux":
		return exec.Command("xdg-open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	default:
		return ErrUnsupportedPlatform
	}
}

func (p *prompt) Ask(message string) (string, error) {
	_, err := fmt.Fprintf(p.w, "%s: ", message)
	if err != nil {
		return "", err
	}

	value, err := bufio.NewReader(p.r).ReadString('\n')
	if err != nil && value == "" {
		return "", err
	}

	value = strings.TrimSuffix(value, "\n")
	value = strings.TrimSuffix(value, "\r")

	if err != nil {
		return value, err
	}

	return value, nil
}

func (p *prompt) Password(message string) (string, error) {
	_, err := fmt.Fprintf(p.w, "%s: ", message)
	if err != nil {
		return "", err
	}

	byteVal, err := term.ReadPassword(int(p.r.Fd()))
	if err != nil {
		return "", err
	}

	_, err = fmt.Fprintln(p.w)

	return string(byteVal), err
}

type Bot map[string]string

func (b Bot) Print(message string) error {
	// If we need to open an URL, print a newline
	if result := AuthenticateURL.FindStringSubmatch(message); len(result) > 1 {
		return errors.New("cannot open URL in bot mode")
	}

	return nil
}

func (b Bot) Ask(message string) (string, error) {
	value, ok := b[message]
	if !ok {
		return "", fmt.Errorf("no default value for %s", message)
	}

	return value, nil
}

func (b Bot) Password(message string) (string, error) {
	return b.Ask(message)
}
