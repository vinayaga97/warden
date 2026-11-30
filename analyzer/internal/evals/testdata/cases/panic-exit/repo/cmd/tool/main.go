package main

import (
	"log"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: tool <arg>")
	}
	if os.Args[1] == "boom" {
		panic("main may panic")
	}
	os.Exit(0)
}
