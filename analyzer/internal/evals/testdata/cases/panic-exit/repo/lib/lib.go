package lib

import (
	"errors"
	"log"
	"os"
	"regexp"
)

var re *regexp.Regexp

func init() {
	if os.Getenv("X") == "bad" {
		panic("init may panic")
	}
}

func Parse(s string) int {
	if s == "" {
		panic("empty input")
	}
	return len(s)
}

func MustParse(s string) int {
	if s == "" {
		panic("Must helpers may panic")
	}
	return len(s)
}

func Load(path string) error {
	if path == "" {
		os.Exit(2)
	}
	if _, err := os.Stat(path); err != nil {
		log.Fatalf("stat: %v", err)
	}
	return errors.New("unreachable")
}
