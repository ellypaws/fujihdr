package scripts

import _ "embed"

//go:embed subjects.py
var Subjects string

//go:embed subjects.py.lock
var SubjectsLock string
