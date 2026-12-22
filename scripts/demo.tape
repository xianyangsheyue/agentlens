# VHS tape script to record a crisp terminal GIF for README
# Install VHS: https://github.com/charmbracelet/vhs
# Usage: vhs scripts/demo.tape

Output docs/demo.gif
Set FontSize 15
Set Width 1080
Set Height 640
Set Theme "Catppuccin Mocha"

Type "# 1. Record normal and prompt-injected refund traces"
Enter
Type "./bin/agentlens record --case normal --trace-id tr_001"
Enter
Sleep 1.2s

Type "./bin/agentlens record --case injected --trace-id tr_002"
Enter
Sleep 1.2s

Type "# 2. Offline deterministic replay (100% fidelity)"
Enter
Type "./bin/agentlens replay --trace tr_001 --deterministic"
Enter
Sleep 1.5s

Type "# 3. Rust rules engine locates First Deviation at Step 7"
Enter
Type "./bin/agentlens audit --trace tr_002"
Enter
Sleep 2s

Type "# 4. Pre-write CI gate blocks hijack before DB write (refunds = 0)"
Enter
Type "./bin/agentlens gate --case injected --fail-on first_deviation"
Enter
Sleep 2.5s
