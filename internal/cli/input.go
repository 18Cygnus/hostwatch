package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"unicode/utf8"
	"unsafe"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/config"
)

var errPasswordRule = errors.New("a password has 12 to 128 characters")

type input struct {
	file    *os.File
	lines   *bufio.Reader
	prompts io.Writer
}

func newInput(file *os.File, prompts io.Writer) input {
	return input{file, bufio.NewReaderSize(file, 4096), prompts}
}

func termios(f *os.File, request uintptr, state *syscall.Termios) bool {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), request, uintptr(unsafe.Pointer(state)))
	return errno == 0
}

func (in input) line() (string, error) {
	line, err := in.lines.ReadSlice('\n')
	switch {
	case errors.Is(err, bufio.ErrBufferFull):
		return "", errors.New("the line on standard input is too long")
	case errors.Is(err, io.EOF) && len(line) == 0:
		return "", errors.New("standard input ended before a line was read")
	case err != nil && !errors.Is(err, io.EOF):
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r"), nil
}

func (in input) ask(ctx context.Context, prompt string) (string, error) {
	fmt.Fprint(in.prompts, prompt)
	type answer struct {
		line string
		err  error
	}
	answered := make(chan answer, 1)
	go func() {
		line, err := in.line()
		answered <- answer{line, err}
	}()
	select {
	case a := <-answered:
		return a.line, a.err
	case <-ctx.Done():
		return "", errors.New("cancelled, nothing changed")
	}
}

func (in input) publicURL(ctx context.Context, configured string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	var state syscall.Termios
	if !termios(in.file, syscall.TCGETS, &state) {
		return "", errors.New("the hub has no public URL yet: pass --public-url")
	}
	typed, err := in.ask(ctx, "Public URL of this hub, such as https://hub.example.net: ")
	if err != nil {
		return "", err
	}
	origin, ok := config.PublicOrigin(typed)
	if !ok {
		return "", errors.New("the public URL must be an http or https origin with no path")
	}
	return origin, nil
}

func checkPassword(password string) error {
	if !utf8.ValidString(password) {
		return errors.New("a password must be UTF-8 text, as a browser sends it")
	}
	if !auth.ValidPassword(password) {
		return errPasswordRule
	}
	return nil
}

func (in input) newPassword(ctx context.Context) (string, error) {
	var shown syscall.Termios
	if !termios(in.file, syscall.TCGETS, &shown) {
		password, err := in.line()
		if err != nil {
			return "", err
		}
		return password, checkPassword(password)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	hidden := shown
	hidden.Lflag &^= syscall.ECHO
	if !termios(in.file, syscall.TCSETS, &hidden) {
		return "", errors.New("this terminal cannot hide what is typed: give the password on standard input")
	}
	defer termios(in.file, syscall.TCSETS, &shown)
	typed := func(prompt string) (string, error) {
		defer fmt.Fprintln(in.prompts)
		return in.ask(ctx, prompt)
	}
	password, err := typed("New password: ")
	if err == nil {
		err = checkPassword(password)
	}
	if err != nil {
		return "", err
	}
	again, err := typed("The same password again: ")
	if err == nil && again != password {
		err = errors.New("the two passwords differ, nothing changed")
	}
	return password, err
}
