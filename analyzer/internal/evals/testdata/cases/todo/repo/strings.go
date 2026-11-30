package main

// Fixture source embedded in a string literal is not a comment.
var fixture = "package x\n// TODO: not a real comment\n"

/*
FIXME: block comments count too
*/
var _ = fixture
