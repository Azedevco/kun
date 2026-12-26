package lsp

import "testing"

// Correctly formatted code must come out as it went in, and flattened code must get it back.
func TestFormatBodiesWithoutBraces(t *testing.T) {
	src := `package a

fun f(a: Boolean, b: Boolean, xs: List<Int>): Int {
    if (a)
        return 1
    if (a &&
        b)
        return 2
    if (a) // why
        // more
        xs.map { it }
            .filter {
                it > 1
            }
    else if (b)
        g()
    else
        h()
    for (x in xs)
        if (x > 1)
            g()
        else
            h()
    while (a)
        g()
    do {
        g()
    } while (a)
    h()
    val v = if (a)
        1
    else
        -2
    val w =
        if (a)
            1
        else
            2
    val z = if (a) 1
    else 2
    if (a)
    {
        g()
    }
    if (a) g() else
        h()
    when {
        a -> if (b)
            g()
        else
            h()
        else ->
            g()
    }
    foo(if (a)
        1
    else 2)
    return if (a) 1 else 2
}
`
	if got := Format(src, "    ", 0, 1<<30); got != src {
		t.Errorf("formatted code changed:\n%s", got)
	}
}
