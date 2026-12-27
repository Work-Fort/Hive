// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

// newAttachmentsCmd returns the attachments command of 'hive memory' and
// 'hive docs' (noun). Both work on documents of every kind.
func newAttachmentsCmd(opts *cliclient.Options, jsonOut *bool, noun string) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "attachments",
		Aliases: []string{"attachment", "att"},
		Short:   "Manage the files attached to a document",
		Long: "Files of any type can be attached to a document. Whoever may read the document may\n" +
			"list and download them; whoever may change it may add and delete them. They are\n" +
			"deleted with the document. By default a file may have at most 10 MiB, and a document\n" +
			"50 files with 50 MiB in total.",
		Example: "  hive " + noun + " attachments list <doc-id>\n" +
			"  hive " + noun + " attachments add <doc-id> ./diagram.png\n" +
			"  hive " + noun + " attachments get <doc-id> <att-id> -o ./diagram.png\n" +
			"  hive " + noun + " attachments rm <doc-id> <att-id>",
	}

	list := &cobra.Command{
		Use:     "list <doc-id>",
		Aliases: []string{"ls"},
		Short:   "List the files attached to a document, oldest first",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			files, err := c.ListDocumentAttachments(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if *jsonOut {
				items := make([]json.RawMessage, len(files))
				for i, f := range files {
					if items[i], err = wire.Marshal(f); err != nil {
						return err
					}
				}
				return writeJSON(cmd.OutOrStdout(), items)
			}
			for _, f := range files {
				printAttachmentLine(cmd.OutOrStdout(), "", f)
			}
			return nil
		},
	}

	var name, contentType string
	add := &cobra.Command{
		Use:     "add <doc-id> <file-path>",
		Aliases: []string{"upload"},
		Short:   "Attach a file to a document",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[1])
			if err != nil {
				return fmt.Errorf("read file: %w", err)
			}
			if name == "" {
				name = filepath.Base(args[1])
			}
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			f, err := c.UploadDocumentAttachment(cmd.Context(), args[0], client.AttachmentUpload{Filename: name, ContentType: contentType, Data: data})
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeProtoJSON(cmd.OutOrStdout(), f)
			}
			printAttachmentLine(cmd.OutOrStdout(), "", f)
			return nil
		},
	}
	add.Flags().StringVar(&name, "name", "", "File name to store (default: the name of the file)")
	add.Flags().StringVar(&contentType, "content-type", "", "MIME type (default: detected)")

	var output string
	var force bool
	get := &cobra.Command{
		Use:     "get <doc-id> <att-id>",
		Aliases: []string{"download"},
		Short:   "Download a file attached to a document",
		Long: "Writes the file under its own name in the current directory, or to --output (- for\n" +
			"stdout). An existing file is only replaced with --force.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			f, err := c.DownloadDocumentAttachment(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			if output == "-" {
				_, err := cmd.OutOrStdout().Write(f.Data)
				return err
			}
			path := output
			if path == "" {
				if path, err = localFilename(f.Filename); err != nil {
					return err
				}
			}
			if err := writeNewFile(path, f.Data, force); err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"id": args[1], "path": path, "size_bytes": len(f.Data), "sha256": f.SHA256})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Wrote %s (%s)\n", path, formatBytes(int64(len(f.Data))))
			return nil
		},
	}
	get.Flags().StringVarP(&output, "output", "o", "", "File to write, or - for stdout (default: ./<filename>)")
	get.Flags().BoolVar(&force, "force", false, "Replace an existing file")

	rm := &cobra.Command{
		Use:     "rm <doc-id> <att-id>",
		Aliases: []string{"delete"},
		Short:   "Delete a file attached to a document",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			if err := c.DeleteDocumentAttachment(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"id": args[1], "status": "deleted"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted attachment %s\n", args[1])
			return nil
		},
	}

	cmd.AddCommand(list, add, get, rm)
	return cmd
}

// printAttachmentSummary prints the files attached to document id, if any.
// The document was printed already, so a failure is only a warning, and
// nothing at all for a daemon that has no attachments yet.
func printAttachmentSummary(cmd *cobra.Command, c *client.Client, id string) {
	files, err := c.ListDocumentAttachments(cmd.Context(), id)
	if err != nil {
		if !errors.Is(err, client.ErrNotFound) {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: list attachments: %v\n", err)
		}
		return
	}
	if len(files) == 0 {
		return
	}
	fmt.Fprint(cmd.OutOrStdout(), "\nAttachments:\n")
	for _, f := range files {
		printAttachmentLine(cmd.OutOrStdout(), "  ", f)
	}
}

func printAttachmentLine(w io.Writer, indent string, f *hivev1.DocumentAttachment) {
	fmt.Fprintf(w, "%s%s\t%s\t%s\t%s\n", indent, f.GetId(), f.GetFilename(), f.GetContentType(), formatBytes(f.GetSizeBytes()))
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// writeProtoJSON is writeJSON for a Proto message.
func writeProtoJSON(w io.Writer, m proto.Message) error {
	raw, err := wire.Marshal(m)
	if err != nil {
		return err
	}
	return writeJSON(w, json.RawMessage(raw))
}

// localFilename returns the name to write a downloaded file under. It never
// leaves the current directory, whatever name the server sent.
func localFilename(name string) (string, error) {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	if name == "" || !filepath.IsLocal(name) || name == "." {
		return "", errors.New("the server sent no usable file name: pass --output")
	}
	return name, nil
}

// writeNewFile writes data to path. It fails when path exists, unless force
// is set.
func writeNewFile(path string, data []byte, force bool) error {
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s exists: pass --force to replace it, or --output for another file", path)
	}
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
