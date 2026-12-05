package clsp

import (
	clvm "github.com/synthlike/go-clvm"
)

// defaultMacrosSrc are the built-in macros, compiled in order; each later
// macro may use the earlier ones. defmacro and list are given precompiled,
// since they are needed to define macros at all.
var defaultMacrosSrc = []string{
	`
    ; we have to compile this externally, since it uses itself
    ;(defmacro defmacro (name params body)
    ;    (qq (list (unquote name) (mod (unquote params) (unquote body))))
    ;)
    (q . ("defmacro"
       (c (q . "list")
          (c (f 1)
             (c (c (q . "mod")
                   (c (f (r 1))
                      (c (f (r (r 1)))
                         (q . ()))))
                (q . ()))))))
    `,
	`
    ;(defmacro list ARGS
    ;    ((c (mod args
    ;        (defun compile-list
    ;               (args)
    ;               (if args
    ;                   (qq (c (unquote (f args))
    ;                         (unquote (compile-list (r args)))))
    ;                   ()))
    ;            (compile-list args)
    ;        )
    ;        ARGS
    ;    ))
    ;)
    (q "list"
        (a (q #a (q #a 2 (c 2 (c 3 (q))))
                 (c (q #a (i 5
                             (q #c (q . 4)
                                   (c 9 (c (a 2 (c 2 (c 13 (q))))
                                           (q)))
                             )
                             (q 1))
                           1)
                    1))
            1))
    `,
	`
    (defmacro function (BODY)
        (qq (opt (com (q . (unquote BODY))
                 (qq (unquote (macros)))
                 (qq (unquote (symbols)))))))
    `,
	`
    (defmacro if (A B C)
      (qq (a
          (i (unquote A)
             (function (unquote B))
             (function (unquote C)))
          @)))
    `,
	// like list, but taking its arguments as one list (used by
	// destructuring defun-inline)
	`
    (q "__chia__enlist"
        (a (q #a (q #a 2 (c 2 (c 3 (q))))
                 (c (q #a (i 5
                             (q #c (q . 4)
                                   (c 9 (c (a 2 (c 2 (c 13 (q))))
                                           (q)))
                             )
                             (q 1))
                           1)
                    1))
            2))
    `,
	// / is implemented with divmod
	`
    (defmacro / (A B) (qq (f (divmod (unquote A) (unquote B)))))
    `,
}

// defaultMacroLookup returns the built-in macro table, building it once per
// allocator.
func (c *Compiler) defaultMacroLookup(a *clvm.Allocator) (clvm.NodePtr, error) {
	st := c.allocState(a)
	if st.haveMacros {
		return st.defaultMacros, nil
	}
	run, err := Assemble(a, "(a (com 2 3) 1)")
	if err != nil {
		return clvm.Nil, err
	}
	lookup := clvm.Nil
	for _, src := range defaultMacrosSrc {
		m, err := Assemble(a, src)
		if err != nil {
			return clvm.Nil, err
		}
		env, err := a.NewPair(m, lookup)
		if err != nil {
			return clvm.Nil, err
		}
		compiled, err := c.run(a, run, env)
		if err != nil {
			return clvm.Nil, err
		}
		if lookup, err = a.NewPair(compiled, lookup); err != nil {
			return clvm.Nil, err
		}
	}
	st.defaultMacros, st.haveMacros = lookup, true
	return lookup, nil
}
