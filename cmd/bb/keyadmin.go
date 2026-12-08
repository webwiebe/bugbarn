package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
)

// cmdKeyRequests lists the open key requests and decides one. Listing works
// with an admin API key. Deciding mints or refuses a key, so the server takes
// only a signed-in admin session (bb login --username); an API key gets a 403.
// The approved key goes to the requester's poll, never to this command.
func cmdKeyRequests(args []string) error {
	fs := flag.NewFlagSet("key-requests", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	const usage = "usage: bb key-requests [approve|deny <id>]"
	client, err := newClient()
	if err != nil {
		return err
	}
	switch fs.NArg() {
	case 0:
		data, err := client.get("/api/v1/key-requests")
		if err != nil {
			return err
		}
		return writeRaw(data)
	case 2:
		verb, id := fs.Arg(0), fs.Arg(1)
		if verb != "approve" && verb != "deny" {
			return errors.New(usage)
		}
		if _, err := client.post("/api/v1/key-requests/"+url.PathEscape(id)+"/"+verb, nil); err != nil {
			return err
		}
		fmt.Printf("%s key request %s\n", map[string]string{"approve": "approved", "deny": "denied"}[verb], id)
		return nil
	}
	return errors.New(usage)
}

// revokeAPIKey deletes one API key by its numeric id (see bb apikeys).
func revokeAPIKey(id string) error {
	client, err := newClient()
	if err != nil {
		return err
	}
	if _, err := client.do("DELETE", "/api/v1/apikeys/"+url.PathEscape(id), nil); err != nil {
		return err
	}
	fmt.Printf("revoked api key %s\n", id)
	return nil
}

// setAPIKeyEnvironment binds a key to an environment, or releases it with "".
func setAPIKeyEnvironment(id, environment string) error {
	client, err := newClient()
	if err != nil {
		return err
	}
	body := map[string]string{"environment": environment}
	if _, err := client.do("PUT", "/api/v1/apikeys/"+url.PathEscape(id)+"/environment", body); err != nil {
		return err
	}
	if environment == "" {
		fmt.Printf("released api key %s from its environment\n", id)
		return nil
	}
	fmt.Printf("bound api key %s to %s\n", id, environment)
	return nil
}
