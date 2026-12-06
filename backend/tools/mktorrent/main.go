// Command mktorrent builds a v1 .torrent file from a file or directory.
// It is a development helper used to create local test fixtures without
// relying on external trackers:
//
//	go run ./tools/mktorrent -piece 262144 -name "my-folder" -out test.torrent ./path/to/content
package main

import (
	"crypto/sha1"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

type entry struct {
	rel  []string
	size int64
	abs  string
}

func main() {
	pieceLen := flag.Int64("piece", 262144, "piece length in bytes")
	name := flag.String("name", "", "torrent name (defaults to the base name of the content path)")
	out := flag.String("out", "", "output .torrent path (required)")
	announce := flag.String("announce", "", "optional tracker URL")
	flag.Parse()
	if *out == "" || flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: mktorrent -out FILE.torrent [-piece N] [-name NAME] [-announce URL] CONTENT")
		os.Exit(2)
	}
	root := flag.Arg(0)
	if *name == "" {
		*name = filepath.Base(filepath.Clean(root))
	}
	entries, err := collect(root)
	if err != nil {
		fail(err)
	}
	info, err := buildInfo(entries, *name, *pieceLen)
	if err != nil {
		fail(err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		fail(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: infoBytes, Announce: *announce}
	mi.SetDefaults()
	f, err := os.Create(*out)
	if err != nil {
		fail(err)
	}
	if err := mi.Write(f); err != nil {
		f.Close()
		fail(err)
	}
	if err := f.Close(); err != nil {
		fail(err)
	}
	fmt.Printf("infohash=%s pieces=%d files=%d bytes=%d out=%s\n",
		mi.HashInfoBytes().HexString(), info.NumPieces(), len(entries), info.TotalLength(), *out)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "mktorrent:", err)
	os.Exit(1)
}

// collect lists the files of root in deterministic order with path components relative to root.
func collect(root string) ([]entry, error) {
	st, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return []entry{{rel: []string{filepath.Base(root)}, size: st.Size(), abs: root}}, nil
	}
	var out []entry
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, entry{rel: strings.Split(filepath.ToSlash(rel), "/"), size: info.Size(), abs: p})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return strings.Join(out[i].rel, "/") < strings.Join(out[j].rel, "/") })
	return out, nil
}

// buildInfo assembles the info dictionary, hashing piece by piece across file boundaries.
func buildInfo(entries []entry, name string, pieceLen int64) (*metainfo.Info, error) {
	info := &metainfo.Info{PieceLength: pieceLen, Name: name}
	if len(entries) == 1 {
		info.Length = entries[0].size
	} else {
		for _, e := range entries {
			info.Files = append(info.Files, metainfo.FileInfo{Length: e.size, Path: e.rel})
		}
	}
	hasher := sha1.New()
	buf := make([]byte, 64<<10)
	var pieces []byte
	var inPiece int64
	for _, e := range entries {
		f, err := os.Open(e.abs)
		if err != nil {
			return nil, err
		}
		for {
			n, rerr := f.Read(buf)
			if n > 0 {
				// Pieces span file boundaries, so a chunk may need to be split.
				chunk := buf[:n]
				for len(chunk) > 0 {
					take := int(min(pieceLen-inPiece, int64(len(chunk))))
					hasher.Write(chunk[:take])
					chunk = chunk[take:]
					inPiece += int64(take)
					if inPiece == pieceLen {
						pieces = hasher.Sum(pieces)
						hasher.Reset()
						inPiece = 0
					}
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				f.Close()
				return nil, rerr
			}
		}
		f.Close()
	}
	if inPiece > 0 {
		pieces = hasher.Sum(pieces)
	}
	info.Pieces = pieces
	return info, nil
}
