// Command lint-sqlc reports static SQL passed to database calls in production Go.
package main

import (
	"fmt"
	"os"
)

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	write := len(os.Args) > 1 && os.Args[1] == "-write-baseline"
	if write {
		found, err := Collect(root)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := WriteBaseline(root, found); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("wrote %d baseline entries\n", len(found))
		return
	}
	findings, err := Check(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if len(findings) == 0 {
		fmt.Println("OK: no new static SQL outside sqlc.")
		return
	}
	for _, finding := range findings {
		fmt.Printf("%s:%d: %s\n", finding.Path, finding.Line, finding.Message)
	}
	os.Exit(1)
}
