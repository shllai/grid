// Command whats-new validates release posts and generates the Grid Pages static site.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"grid/internal/announce"
)

// errUsage marks a usage failure the flag package has already reported; main
// exits 2 without printing a second diagnostic.
var errUsage = errors.New("usage")

func main() {
	log.SetFlags(0)
	err := run(os.Args[1:], os.Stdout)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return
	case errors.Is(err, errUsage):
		os.Exit(2)
	case err != nil:
		log.Fatal(err)
	}
}

// run parses the command's flags and performs one build or check. It returns
// errors instead of exiting so tests can drive every flag combination.
func run(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("whats-new", flag.ContinueOnError)
	source := flags.String("source", "../../docs/whats-new", "directory containing What's new posts")
	output := flags.String("output", "", "empty output directory")
	releasedThrough := flags.String("released-through", "", "released version whose minor bounds a public build (required unless --upcoming or --skip-notes)")
	upcoming := flags.Bool("upcoming", false, "build a preview with every release post and the templates")
	checkPost := flags.String("check-post", "", "check whether this release minor has a post folder")
	linkScript := flags.String("link-script", "", "path to the static POSIX sh script served at /link")
	skipNotes := flags.Bool("skip-notes", false, "omit release note generation and emit reserved / (plus optional /link) only")
	serve := flags.Bool("serve", false, "serve the generated site on a free loopback port")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errUsage
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return errUsage
	}
	if *checkPost != "" {
		dir := os.DirFS(*source)
		present, err := announce.PostExists(dir, *checkPost)
		if err != nil {
			return err
		}
		if present {
			fmt.Fprintln(stdout, "present")
		} else {
			fmt.Fprintln(stdout, "missing")
		}
		return nil
	}
	if *output == "" {
		return errors.New("--output is required")
	}

	opts := announce.PagesSiteOptions{
		LinkScriptPath: strings.TrimSpace(*linkScript),
	}
	if !*skipNotes {
		if !*upcoming && *releasedThrough == "" {
			return errors.New("--released-through is required unless --upcoming or --skip-notes is set")
		}
		opts.Source = os.DirFS(*source)
		opts.PostSite = announce.PostSiteOptions{
			Released: *releasedThrough,
			Upcoming: *upcoming,
		}
	}

	if err := announce.WritePagesSite(*output, opts, time.Now()); err != nil {
		return err
	}
	if *serve {
		return servePreview(*output, !*skipNotes, opts.LinkScriptPath != "")
	}
	return nil
}

func newPreviewHandler(directory string) http.Handler {
	files := http.FileServer(http.Dir(directory))
	linkPath := filepath.Join(directory, announce.LinkScriptOutputName)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == "/"+announce.LinkScriptOutputName {
			if info, err := os.Stat(linkPath); err == nil && info.Mode().IsRegular() {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			}
		}
		files.ServeHTTP(w, r)
	})
}

func servePreview(directory string, hasNotes, hasLink bool) error {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	origin := "http://" + listener.Addr().String()
	fmt.Printf("Grid Pages preview: %s/\n", origin)
	if hasNotes {
		releaseBase := origin + "/" + announce.ReleaseBasePath + "/"
		fmt.Printf("What's new archive: %s\n", releaseBase)
		fmt.Printf("Start the dev app with VITE_WHATS_NEW_BASE=%s just dev\n", releaseBase)
	}
	if hasLink {
		fmt.Printf("Link bootstrap script: %s/%s\n", origin, announce.LinkScriptOutputName)
	}
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler:           newPreviewHandler(directory),
	}
	return server.Serve(listener)
}
