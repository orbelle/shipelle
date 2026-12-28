package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

const imagesUsage = "shipelle: usage: shipelle images prune <app> --keep N [--keep-image TAG|DIGEST,...] [--dry-run] [--env NAME] [--json]   (N >= 1)"

func imagesCmd(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "prune" {
		fmt.Fprintln(stderr, imagesUsage)
		return 2
	}
	var keep *int
	var dryRun *bool
	images := []string{}
	fs, envName, asJSON, err := readFlags("images prune", args[1:], func(fs *flag.FlagSet) {
		keep = fs.Int("keep", 0, "how many of the newest images stay (required, at least 1)")
		dryRun = fs.Bool("dry-run", false, "show what would be removed, and remove nothing")
		fs.Func("keep-image", "tags or digests of images that also stay, separated by commas; may be given more than once", func(v string) error {
			for _, name := range strings.Split(v, ",") {
				if name = strings.TrimSpace(name); name == "" {
					return errors.New("an empty image name")
				}
				images = append(images, name)
			}
			return nil
		})
	})
	if err != nil || fs.NArg() != 1 || *keep < 1 {
		fmt.Fprintln(stderr, imagesUsage)
		return 2
	}
	app := fs.Arg(0)
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := c.PruneImages(ctx, app, *keep, images, *dryRun)
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not remove images yet: it needs a newer shipelle server release\n", label)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: images prune %s: %v\n", app, err)
		return 1
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	for _, image := range res.Kept {
		fmt.Fprintf(stdout, "keep          %s (%s)\n", imageLine(image), image.Reason)
	}
	verb, list := "removed", res.Removed
	if res.DryRun {
		verb, list = "would remove", res.WouldRemove
	}
	for _, image := range list {
		fmt.Fprintf(stdout, "%-13s %s\n", verb, imageLine(image))
		for _, part := range image.Parts {
			fmt.Fprintf(stdout, "%-13s   part %s\n", verb, part)
		}
	}
	fmt.Fprintf(stdout, "%s %d image(s) of %s in env %s\n", verb, len(list), res.Repository, label)
	return 0
}

func imageLine(image client.RegistryImage) string {
	return fmt.Sprintf("%s %s %s", image.Digest, image.Created.UTC().Format(time.RFC3339), orDash(strings.Join(image.Tags, ",")))
}
