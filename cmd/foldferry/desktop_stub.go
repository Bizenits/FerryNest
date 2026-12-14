//go:build !desktop

package main

const desktopAvailable = false

func runDesktop(dir, link string, hidden bool) {}
