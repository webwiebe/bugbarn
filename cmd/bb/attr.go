package main

import (
	"errors"
	"net/url"
	"strings"
)

// attrFlag collects repeated --attr key=value flags.
type attrFlag []string

func (a *attrFlag) String() string { return strings.Join(*a, ",") }

func (a *attrFlag) Set(v string) error {
	if key, _, ok := strings.Cut(v, "="); !ok || key == "" {
		return errors.New("want key=value")
	}
	*a = append(*a, v)
	return nil
}

func (a attrFlag) add(params url.Values) {
	for _, v := range a {
		params.Add("attr", v)
	}
}
