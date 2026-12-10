package main

import "os"

var embeddedLogoPNG []byte

func init() {
	embeddedLogoPNG, _ = os.ReadFile("logo.png")
}
