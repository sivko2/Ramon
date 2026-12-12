package main

// CheckExact matches a line equal to the check value.
const CheckExact = "exact"

// CheckPrefix matches a line starting with the check value.
const CheckPrefix = "prefix"

// CheckSuffix matches a line ending with the check value.
const CheckSuffix = "suffix"

// CheckContains matches a line containing the check value.
const CheckContains = "contains"

// lineValueVariable is the environment variable passing the check value to awk without escaping.
const lineValueVariable = "RAMDEP_CHECKVALUE"

// lineTextVariable is the environment variable passing the new line text to awk without escaping.
const lineTextVariable = "RAMDEP_TEXT"

// lineEditScript is the awk program removing or replacing the first matching line.
// It reads the values from the environment (no escape processing) and reports the number of changed lines on stderr.
const lineEditScript = `BEGIN { value = ENVIRON["` + lineValueVariable + `"]; text = ENVIRON["` + lineTextVariable + `"]; count = 0 }
{
	matched = 0
	if (checktype == "exact") { matched = ($0 == value) }
	else if (checktype == "prefix") { matched = (substr($0, 1, length(value)) == value) }
	else if (checktype == "suffix") { matched = (length($0) >= length(value) && substr($0, length($0) - length(value) + 1) == value) }
	else if (checktype == "contains") { matched = (index($0, value) > 0) }
	if (matched && count == 0) { count++; if (action == "replace") { print text }; next }
	print
}
END { printf "%d line(s) %s\n", count, (action == "replace" ? "replaced" : "removed") > "/dev/stderr" }`

/*
IsCheckType reports whether a text is a supported check type.

Parameters:
- checkType: Check type to test.

Returns:
- True for exact, prefix, suffix or contains.
 */
func isCheckType(checkType string) bool {
	switch checkType {
	case CheckExact, CheckPrefix, CheckSuffix, CheckContains:
		return true

	default:
		return false
	}
}

/*
AddLineCommand builds a shell command appending a line to an existing remote text file.
The line is skipped when the file already contains it. A missing newline at the end of the file is added first,
so the text always starts on its own line. A missing file is an error.

Parameters:
- file: Remote text file.
- text: Line to add.

Returns:
- Shell command line.
 */
func addLineCommand(file string, text string) string {
	return "( f=" + shellQuote(file) + "\n" +
		"if [ ! -f \"$f\" ]; then echo \"file $f does not exist\" >&2; exit 1; fi\n" +
		"grep -qxF -e " + shellQuote(text) + " -- \"$f\"; found=$?\n" +
		"if [ $found -eq 0 ]; then echo 'line already exists, skipped'; exit 0; fi\n" +
		"if [ $found -gt 1 ]; then exit 1; fi\n" +
		"if [ -s \"$f\" ] && [ -n \"$(tail -c 1 \"$f\")\" ]; then printf '\\n' >> \"$f\" || exit 1; fi\n" +
		"printf '%s\\n' " + shellQuote(text) + " >> \"$f\" && echo 'line added' )"
}

/*
EditLinesCommand builds a shell command removing or replacing the first matching line of a remote text file.
The result is written back into the same file, so its owner and mode are kept.

Parameters:
- file: Remote text file.
- checkType: How lines are matched: exact, prefix, suffix or contains.
- checkValue: Value the lines are matched against.
- text: New line text (replace only).
- replace: True to replace the matching line, false to remove it.

Returns:
- Shell command line.
 */
func editLinesCommand(file string, checkType string, checkValue string, text string, replace bool) string {
	action := "remove"

	if replace {
		action = "replace"
	}

	return "( f=" + shellQuote(file) + "\n" +
		"tmp=$(mktemp) || exit 1\n" +
		lineValueVariable + "=" + shellQuote(checkValue) + " " + lineTextVariable + "=" + shellQuote(text) +
		" awk -v action=" + action + " -v checktype=" + shellQuote(checkType) + " " + shellQuote(lineEditScript) +
		" \"$f\" > \"$tmp\" || { rm -f \"$tmp\"; exit 1; }\n" +
		"cat \"$tmp\" > \"$f\" || { rm -f \"$tmp\"; exit 1; }\n" +
		"rm -f \"$tmp\" )"
}
