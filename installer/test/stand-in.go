//go:build ignore

// What container.sh needs around the container. It is built in the module of the VPN, which has WireGuard:
//
//	go build -C vpn -o stand-in ../installer/test/stand-in.go
//
//	stand-in phone <vpn-svc> <page> <machine>
//		connects as the app of a phone does, and asks for the page through the VPN until somebody ends it. A line for
//		each answer: the second, and the address the page saw. The router of a home passes the port on to the machine.
//		Here the phone goes to the machine itself
//	stand-in account <address>
//		billing-svc, for which every key is good
//
// Built with -ldflags "-X main.version=0.1.2" it is a program of ours that does not start.
package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

const customer = "00000000-0000-4000-8000-0000000e2e01"

var version string

func main() {
	arguments := strings.Join(os.Args[1:], " ")
	switch {
	case version != "" && arguments == "version":
		fmt.Printf("iogridd %s (test)\n", version)
	case version != "" && arguments == "update-host --can":
	case version != "":
		log.Fatal("it does not start")
	case len(os.Args) == 5 && os.Args[1] == "phone":
		log.Fatal(phone(os.Args[2], os.Args[3], os.Args[4]))
	case len(os.Args) == 3 && os.Args[1] == "account":
		log.Fatal(http.ListenAndServe(os.Args[2], http.HandlerFunc(account)))
	default:
		log.Fatal("phone <vpn-svc> <page> <machine> | account <address>")
	}
}

// account answers ValidateApiKey: field 1 says that the key is good, 2 and 3 are the workspace and the customer.
func account(w http.ResponseWriter, _ *http.Request) {
	id := append([]byte{0x0a, byte(len(customer))}, customer...)
	answer := []byte{0x08, 1}
	for _, field := range []byte{0x12, 0x1a} {
		answer = append(append(answer, field, byte(len(id))), id...)
	}
	w.Header().Set("Content-Type", "application/proto")
	_, _ = w.Write(answer)
}

type way struct {
	Key     string   `json:"peer_public_key"`
	At      string   `json:"peer_endpoint"`
	Address string   `json:"inner_ip"`
	Names   []string `json:"dns_servers"`
}

func phone(server, page, machine string) error {
	private, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	its, err := connect(server, private.PublicKey().Bytes())
	if err != nil {
		return err
	}
	log.Printf("the exit is at %s", its.At)
	_, port, err := net.SplitHostPort(its.At)
	if err != nil {
		return err
	}
	key, err := base64.StdEncoding.DecodeString(its.Key)
	if err != nil {
		return err
	}
	address, err := netip.ParseAddr(its.Address)
	if err != nil {
		return err
	}
	var names []netip.Addr
	for _, name := range its.Names {
		names = append(names, netip.MustParseAddr(name))
	}
	card, network, err := netstack.CreateNetTUN([]netip.Addr{address}, names, 1280)
	if err != nil {
		return err
	}
	tunnel := device.NewDevice(card, conn.NewDefaultBind(), device.NewLogger(device.LogLevelError, ""))
	err = tunnel.IpcSet(fmt.Sprintf("private_key=%s\npublic_key=%s\nendpoint=%s\nallowed_ip=0.0.0.0/0\n",
		hex.EncodeToString(private.Bytes()), hex.EncodeToString(key), net.JoinHostPort(machine, port)))
	if err := errors.Join(err, tunnel.Up()); err != nil {
		return err
	}

	through := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: network.DialContext, DisableKeepAlives: true}}
	for {
		if seen, err := ask(through, page); err != nil {
			log.Print(err)
		} else {
			fmt.Println(time.Now().Unix(), seen)
		}
		time.Sleep(time.Second)
	}
}

// connect asks until an exit is on offer.
func connect(server string, public []byte) (way, error) {
	question, err := json.Marshal(map[string]string{
		"customer_id": customer, "region": "auto", "api_key": "1111222233334444",
		"client_public_key": base64.StdEncoding.EncodeToString(public),
	})
	if err != nil {
		return way{}, err
	}
	for until := time.Now().Add(5 * time.Minute); ; time.Sleep(3 * time.Second) {
		answer, status, err := post(server+"/v1/vpn/sessions/mobile", question)
		if err != nil {
			return way{}, err
		}
		if status == http.StatusCreated {
			var its way
			return its, json.Unmarshal(answer, &its)
		}
		if status != http.StatusServiceUnavailable || time.Now().After(until) {
			return way{}, fmt.Errorf("no exit: %d %s", status, answer)
		}
	}
}

func post(url string, question []byte) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(question))
	if err != nil {
		return nil, 0, err
	}
	r.Header.Set("Content-Type", "application/json")
	said, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, 0, err
	}
	defer said.Body.Close()
	answer, err := io.ReadAll(said.Body)
	return answer, said.StatusCode, err
}

var seenAs = regexp.MustCompile(`(?m)^ip=(\S+)$`)

func ask(through *http.Client, page string) (string, error) {
	said, err := through.Get(page)
	if err != nil {
		return "", err
	}
	defer said.Body.Close()
	words, err := io.ReadAll(said.Body)
	if err != nil {
		return "", err
	}
	seen := seenAs.FindSubmatch(words)
	if seen == nil {
		return "", fmt.Errorf("%s: %s", page, said.Status)
	}
	return string(seen[1]), nil
}
