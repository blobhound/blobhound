package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"blobhound/internal/client"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"
)

const (
	defaultAPIURL = "https://api.blobhound.ai"
)

const hostedLimits = `16 MiB per file
5 GiB total per user
`

func clientConfig() client.Config {
	cache, err := os.UserCacheDir()
	if err == nil {
		cache = filepath.Join(cache, "blobhound")
	}
	cfg := client.Config{
		CacheDir: cache,
		API:      cmp.Or(os.Getenv("BLOBHOUND_URL"), defaultAPIURL),

		AllowLoopbackHTTP: os.Getenv("BLOBHOUND_ALLOW_LOOPBACK_HTTP") == "1",
		Storage:           os.Getenv("BLOBHOUND_STORAGE"),
	}
	endpoint, bucket, style := os.Getenv("BLOBHOUND_S3_ENDPOINT"), os.Getenv("BLOBHOUND_S3_BUCKET"), os.Getenv("BLOBHOUND_S3_STYLE")
	if cfg.Storage == "s3" || cfg.Storage == "" && (endpoint != "" || bucket != "" || style != "") {
		cfg.S3 = &client.S3Config{
			Endpoint: endpoint, Bucket: bucket, Style: style,
			Region: os.Getenv("AWS_REGION"), AccessKey: os.Getenv("AWS_ACCESS_KEY_ID"),
			SecretKey: os.Getenv("AWS_SECRET_ACCESS_KEY"), SessionToken: os.Getenv("AWS_SESSION_TOKEN"),
		}
	}
	return cfg
}

func storageClient(ctx context.Context, allowPrompt bool) (*client.Client, error) {
	id, err := readIdentity(ctx, allowPrompt)
	if err != nil {
		return nil, err
	}
	return client.New(clientConfig(), id)
}

// Keep stdin reads interruptible so a cancelled command can unwind its defers.
type commandInput struct {
	ctx  context.Context
	file *os.File
}

func main() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	os.Exit(execute(os.Args[1:], signals))
}

func execute(args []string, signals chan os.Signal) int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var err error
	done := make(chan struct{})
	go func() {
		err = run(ctx, args)
		close(done)
	}()
	select {
	case sig := <-signals:
		cancel()
		signal.Stop(signals)
		<-done // Let the command restore the terminal and remove temporary files.
		if sig == os.Interrupt {
			if term.IsTerminal(int(os.Stderr.Fd())) {
				fmt.Fprintln(os.Stderr)
			}
			return 130
		}
		return 143
	case <-done:
		signal.Stop(signals)
		if err == nil {
			return 0
		}
		logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
		logger.Error("blobhound", "error", diagnostic(err))
		return 1
	}
}

// File paths may contain user metadata. A URL may be a storage capability.
// Cobra also quotes unrecognized commands, which can contain pasted secrets.
func diagnostic(err error) string {
	var path *os.PathError
	var request *url.Error
	switch {
	case errors.As(err, &request):
		return "network request failed"
	case errors.As(err, &path):
		return "local file operation failed: " + path.Err.Error()
	case strings.HasPrefix(err.Error(), "unknown command"):
		return "unknown command, see blobhound help"
	default:
		return err.Error()
	}
}

func fieldFlags(f *pflag.FlagSet, m *client.Fields) {
	f.StringVar(&m.Project, "project", "", "project name or slug")
	f.StringVar(&m.Kind, "kind", "", "document type ("+strings.Join(client.Kinds, ", ")+")")
	f.StringVar(&m.Period, "period", "", "period covered (2026, 2026-Q3 or 2026-09)")
	f.StringVar(&m.FileDate, "file-date", "", "document date (YYYY-MM-DD)")
	f.StringVar(&m.Source, "source", "", "conversation ID or URL")
	f.StringArrayVar(&m.Tags, "tag", nil, "topic or entity (repeatable, all required for search)")
}

func run(ctx context.Context, args []string) error {
	root := &cobra.Command{
		Use:           "blobhound",
		Version:       "0.0.2",
		Short:         "Save encrypted files and find them by description",
		SilenceErrors: true, SilenceUsage: true,
	}
	root.Long = root.Short + `.

Need keys? Run blobhound init once or restore a backup with blobhound recover.
By default, blobhound stores your keys in your OS keyring.
Then run blobhound verify for free cloud storage or connect your own S3 bucket.
Both options encrypt files on your device.

Hosted storage keeps the latest version without a time limit. Older versions
expire 14 days after replacement or their last download, whichever is later.
We can’t guarantee file access or recovery. Keep a separate copy of important files.

Free cloud storage from blobhound
` + hostedLimits
	root.AddCommand(&cobra.Command{
		Use: "limits", Short: "Show the maximum file size and total free storage per user", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := io.WriteString(cmd.OutOrStdout(), hostedLimits)
			return err
		},
	})
	root.CompletionOptions.DisableDefaultCmd = true
	addTelemetry(root)
	root.AddCommand(mcpCommand(), mcpRegistrationCommand())
	root.SetFlagErrorFunc(func(*cobra.Command, error) error { return errors.New("invalid flags, see command help") })
	for name, help := range map[string]string{
		"init":    "Create your first keys (OS keyring by default)",
		"export":  "Write an encrypted backup of your identity to stdout",
		"recover": "Restore your identity from an encrypted backup on stdin",
	} {
		root.AddCommand(&cobra.Command{Use: name, Short: help, Args: cobra.ExactArgs(0), RunE: func(*cobra.Command, []string) error {
			return identityCommand(ctx, name)
		}})
	}
	remote := func(use, help string, count cobra.PositionalArgs, fn func(*client.Client, []string) error) *pflag.FlagSet {
		cmd := &cobra.Command{Use: use, Short: help, Args: count, RunE: func(_ *cobra.Command, args []string) error {
			c, err := storageClient(ctx, true)
			if err != nil {
				return err
			}
			return fn(c, args)
		}}
		root.AddCommand(cmd)
		return cmd.Flags()
	}
	var requestOnly, codeOnly bool
	verification := remote("verify", "Get free encrypted storage with a one-time code sent to your email", cobra.NoArgs, func(c *client.Client, _ []string) error {
		if requestOnly && codeOnly {
			return errors.New("choose only one verification step")
		}
		return verifyEmail(ctx, c, requestOnly, codeOnly)
	})
	verification.BoolVar(&requestOnly, "request-only", false, "send a code to your email and enter it later")
	verification.BoolVar(&codeOnly, "code-only", false, "enter a code you already received")
	one := cobra.ExactArgs(1)
	var m client.Metadata
	var update string
	var putFlags *pflag.FlagSet
	putFlags = remote("put FILE|-", "Upload a new file or use --update ID to save a new version (up to 16 MiB)", one, func(c *client.Client, a []string) error {
		var src io.Reader = commandInput{ctx, os.Stdin}
		if a[0] != "-" {
			f, err := os.Open(a[0]) // #nosec G304 -- explicit input path supplied by the local CLI user
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()
			src = f
		}
		if putFlags.Changed("update") {
			return printResult(c.Update(ctx, update, m, src))
		}
		if m.Name == "" {
			m.Name = filepath.Base(a[0])
			if a[0] == "-" {
				m.Name = "stdin"
			}
		}
		return printResult(c.Put(ctx, m, src))
	})
	fieldFlags(putFlags, &m.Fields)
	putFlags.StringVar(&update, "update", "", "current version ID to update (inherits omitted file details)")
	putFlags.StringVar(&m.Name, "name", "", "name (defaults to basename or stdin)")
	putFlags.StringVar(&m.Description, "description", "", "what the file contains and why it matters")
	remote("versions ID", "Show available versions newest first by file or version ID", one, func(c *client.Client, a []string) error {
		return printResult(c.Versions(ctx, a[0]))
	})
	var out string
	flags := remote("get ID", "Verify and decrypt one version by its exact ID", one, func(c *client.Client, a []string) error {
		r, err := c.Get(ctx, a[0])
		if err != nil {
			return err
		}
		if out == "-" {
			_, err = io.Copy(os.Stdout, r)
		} else {
			err = writeNew(out, r)
		}
		return errors.Join(err, r.Close())
	})
	flags.StringVar(&out, "out", "-", "new private output file or - for stdout")
	var q client.SearchOptions
	flags = remote("search [QUERY]", "Find files by meaning with on-device embeddings, keywords or filters", cobra.MaximumNArgs(1), func(c *client.Client, a []string) error {
		if len(a) > 0 {
			q.Query = a[0]
		}
		return printResult(c.Search(ctx, q))
	})
	fieldFlags(flags, &q.Fields)
	flags.StringVar(&q.Format, "format", "", "file extension")
	flags.StringVar(&q.FileFrom, "file-from", "", "earliest document date, inclusive (YYYY-MM-DD)")
	flags.StringVar(&q.FileTo, "file-to", "", "latest document date, inclusive (YYYY-MM-DD)")
	flags.StringVar(&q.SavedSince, "saved-since", "", "uploaded at or after a UTC date or RFC3339 time")
	flags.StringVar(&q.SavedBefore, "saved-before", "", "uploaded before a UTC date or RFC3339 time")
	flags.BoolVar(&q.KeywordOnly, "keyword-only", false, "match keywords without related terms")
	flags.IntVar(&q.Limit, "limit", 10, "number of matches (1-100)")
	var limit int
	var after string
	flags = remote("list", "List current versions in object ID order", cobra.ExactArgs(0), func(c *client.Client, _ []string) error {
		return printResult(c.List(ctx, limit, after))
	})
	flags.IntVar(&limit, "limit", 50, "page size (1-100)")
	flags.StringVar(&after, "after", "", "cursor from previous page")
	remote("inspect ID", "Verify and decrypt metadata", one, func(c *client.Client, a []string) error {
		return printResult(c.Inspect(ctx, a[0]))
	})
	remote("delete ID", "Delete one version by ID (the newest remaining version becomes current)", one, func(c *client.Client, a []string) error {
		return printResult(map[string]string{"deleted": a[0]}, c.Delete(ctx, a[0]))
	})
	root.SetArgs(args)
	return root.ExecuteContext(ctx)
}

func printResult(v any, err error) error {
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(v)
}

// Identities and retrieved files must never overwrite existing paths.
func writeNew(path string, r io.Reader) error {
	return writeNewFile(nil, path, r)
}

func writeNewFile(dir *os.Root, path string, r io.Reader) error {
	open, remove := os.OpenFile, os.Remove
	if dir != nil {
		open, remove = dir.OpenFile, dir.Remove
	}
	f, err := open(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = remove(path)
	}
	return err
}
