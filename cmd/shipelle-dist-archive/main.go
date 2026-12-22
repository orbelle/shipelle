package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/distarchive"
)

func main() {
	from := flag.String("from", "", "the shipelle server to archive from, such as https://shipelle.example.com")
	own := flag.String("own", "", "this build's own version, never archived")
	keep := flag.Int("keep", 5, "how many earlier versions to keep")
	out := flag.String("out", "", "the dist directory; each version goes to <out>/v<version>")
	flag.Parse()
	if *from == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: shipelle-dist-archive --from URL --own vX.Y.Z --keep N --out DIR")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	got, err := distarchive.Archive(ctx, &http.Client{Timeout: 5 * time.Minute}, *from, *own, *keep, *out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "shipelle-dist-archive:", err)
		os.Exit(1)
	}
	fmt.Printf("archived %d version(s) from %s: %s\n", len(got), *from, strings.Join(got, " "))
}
