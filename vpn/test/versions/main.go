// versions is what updates-on-a-mac.sh needs beside macOS: a key and its signature, a place for versions that can fail,
// somebody at the socket of the whole ioGrid, and programs in the place of ours that do not work.
package main

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// A program in the place of ours is built with these: it says that it is this version, and as a service it "ends" or "hangs".
var is, does string

func main() {
	args := append(os.Args[1:], "", "", "")
	if does != "" {
		switch {
		case args[0] == "version":
			fmt.Println(is)
		case does == "ends":
			os.Exit(1)
		default:
			time.Sleep(time.Hour)
		}
		return
	}
	if err := do(args[0], args[1], args[2]); err != nil {
		log.Fatal(err)
	}
}

func do(what, first, second string) error {
	switch what {
	case "key": // <file>: a new one, and the public half is printed
		public, private, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		fmt.Println(base64.StdEncoding.EncodeToString(public))
		return os.WriteFile(first, private, 0o600)
	case "sign": // <file of the key> <list>: writes <list>.sig
		key, err := os.ReadFile(first)
		if err != nil {
			return err
		}
		list, err := os.ReadFile(second)
		if err != nil {
			return err
		}
		sign := base64.StdEncoding.EncodeToString(ed25519.Sign(key, list))
		return os.WriteFile(second+".sig", []byte(sign+"\n"), 0o644)
	case "serve": // <address> <folder>: prints what is asked for
		return http.ListenAndServe(first, place(second))
	case "whole": // <socket> <file>: the file is the answer to everybody
		l, err := net.Listen("unix", first)
		if err != nil {
			return err
		}
		for {
			c, err := l.Accept()
			if err != nil {
				return err
			}
			if said, err := bufio.NewReader(c).ReadString('\n'); err == nil {
				fmt.Print(said)
				answer, _ := os.ReadFile(second)
				_, _ = c.Write(answer)
			}
			_ = c.Close()
		}
	default: // the app with the sign
		time.Sleep(time.Hour)
		return nil
	}
}

// place gives the files of the folder. With a file "cut" in it the line breaks in the middle of a package, and with a file
// "slow" a package takes half a minute.
type place string

func (p place) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fmt.Println(r.URL.Path)
	b, err := os.ReadFile(filepath.Join(string(p), filepath.Clean(r.URL.Path)))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(string(p), name))
		return err == nil && filepath.Ext(r.URL.Path) == ".pkg"
	}
	w.Header().Set("Content-Length", fmt.Sprint(len(b)))
	if has("cut") {
		_, _ = w.Write(b[:len(b)/2])
		panic(http.ErrAbortHandler)
	}
	for in, part := bytes.NewReader(b), int64(len(b)/30+1); in.Len() > 0; {
		if has("slow") {
			time.Sleep(time.Second)
		}
		if _, err := io.CopyN(w, in, part); err != nil && err != io.EOF {
			return
		}
		_ = http.NewResponseController(w).Flush()
	}
}
