package main

import (
	"crypto/rand"
	"encoding/base64"
	"flag"
	"fmt"
	"os"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/edgeone/blob"
	edgeonestate "github.com/OpenListTeam/OpenList/v4/internal/edgeone/state"
)

func main() {
	username := flag.String("username", "admin", "administrator username")
	flag.Parse()

	password, err := randomPassword()
	if err != nil {
		exitf("generate password: %v", err)
	}
	objects, err := blob.NewFromEnv()
	if err != nil {
		exitf("configure EdgeOne Blob: %v", err)
	}
	store, err := edgeonestate.New(objects, edgeonestate.Config{ContentType: "application/octet-stream"})
	if err != nil {
		exitf("configure EdgeOne state store: %v", err)
	}
	if err := db.InitEdgeOne(store); err != nil {
		exitf("initialize EdgeOne Blob database: %v", err)
	}
	if err := db.ResetEdgeOneAdmin(*username, password); err != nil {
		exitf("reset administrator: %v", err)
	}
	fmt.Printf("username=%s\npassword=%s\n", *username, password)
}

func randomPassword() (string, error) {
	value := make([]byte, 18)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func exitf(format string, values ...any) {
	_, _ = fmt.Fprintf(os.Stderr, format+"\n", values...)
	os.Exit(1)
}
