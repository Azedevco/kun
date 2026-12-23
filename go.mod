module github.com/Azedevco/kun

go 1.24.7

require github.com/Azedevco/KotlineLSP v0.0.0

// Temporary: until KotlineLSP has a tagged release, its working copy has to lie next to this
// one. With a replace, `go install …@latest` does not work.
replace github.com/Azedevco/KotlineLSP => ../KotlineLSP
