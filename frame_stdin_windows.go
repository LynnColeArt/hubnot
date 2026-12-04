package main

import "io"

func openFrameStdin() (io.ReadCloser, error) {
	return nil, frameInputError("invalid_input", "Windows frame inspection requires a regular input file.")
}
