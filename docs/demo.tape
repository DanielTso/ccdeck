Output docs/demo.gif

Set Shell "bash"
Set FontSize 14
Set Width 1200
Set Height 720
Set Padding 12
Set TypingSpeed 40ms
Set Theme "TokyoNight"

Hide
Type 'export PATH="$PWD/bin:$PATH"'
Enter
Type "clear"
Enter
Show

Type "ccdeck --demo --theme tokyo-night"
Enter
Sleep 2s

# Browse sessions and preview
Down
Sleep 700ms
Down
Sleep 700ms
Up
Sleep 700ms
Up
Sleep 800ms

# Open a subagent transcript tab and fold/scroll
Type "A"
Sleep 1500ms
Type "X"
Sleep 800ms

# Switch to Live grid and zoom a pane
Type "2"
Sleep 2s
Type "z"
Sleep 1500ms
Type "z"
Sleep 1s

# Switch to Usage view
Type "3"
Sleep 2s

# Open Settings overlay and preview a theme
Type ","
Sleep 1200ms
Right
Sleep 1200ms
Escape
Sleep 800ms

# Back to Sessions and quit cleanly
Type "1"
Sleep 1200ms
Type "q"
Sleep 500ms
