package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"blobhound/internal/client"
	"golang.org/x/term"
)

// Keep the inbox and code out of process arguments, chat and stdout. Only
// explicit verification prompts for an address or code.
func verifyEmail(ctx context.Context, c *client.Client, requestOnly, codeOnly bool) error {
	if c.UsingS3() {
		return errors.New("your S3 bucket needs no email verification")
	}
	terminal := term.IsTerminal(int(os.Stdin.Fd()))
	lines := bufio.NewScanner(io.LimitReader(commandInput{ctx, os.Stdin}, 1024))
	read := func(prompt string, hide bool) (string, error) {
		if terminal {
			if hide {
				b, err := readHidden(ctx, os.Stdin, prompt)
				defer clear(b)
				if err != nil {
					return "", errors.New("cannot read verification code")
				}
				return strings.TrimSpace(string(b)), nil
			}
			fmt.Fprint(os.Stderr, prompt)
		}
		if !lines.Scan() || strings.TrimSpace(lines.Text()) == "" {
			return "", errors.New("missing verification input, run blobhound verify in your terminal")
		}
		return strings.TrimSpace(lines.Text()), nil
	}
	if !codeOnly {
		email, err := read("🔐 Get free encrypted storage with blobhound.\n   Enter your email › ", false)
		if err != nil {
			return err
		}
		if err = c.RequestCode(ctx, email); err != nil {
			return err
		}
		if requestOnly {
			fmt.Fprintln(os.Stderr, "📬 Check your inbox for an 8-digit code.\n   Run blobhound verify --code-only within 10 minutes.")
			return nil
		}
	}
	if terminal {
		fmt.Fprintln(os.Stderr, "📬 Check your inbox for an 8-digit code. It expires in 10 minutes.")
	}
	for attempt := 1; ; attempt++ {
		code, err := read("   Enter your code (hidden) › ", true)
		if err != nil {
			return err
		}
		err = c.VerifyCode(ctx, code)
		if err == client.ErrInvalidCode && terminal && attempt < 5 {
			fmt.Fprintln(os.Stderr, "   That code didn’t work. Try the one in your latest email.")
			continue
		}
		if err == nil {
			fmt.Fprintln(os.Stderr, "✅ Your encrypted storage is ready!\n   Back up your keys. Your email can’t recover them.")
		}
		return err
	}
}
