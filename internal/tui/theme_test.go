package tui

import (
	"strconv"
	"testing"
)

func TestPerrinMidnightIsDefaultAndOLEDMonoRemainsSelectable(t *testing.T) {
	if DefaultThemeName != "perrin-midnight" {
		t.Fatalf("default theme name = %q, want perrin-midnight", DefaultThemeName)
	}

	midnight, ok := builtinTheme(DefaultThemeName)
	if !ok {
		t.Fatalf("default theme %q is not registered", DefaultThemeName)
	}
	if midnight.Label != "Perrin Midnight" {
		t.Errorf("default label = %q, want Perrin Midnight", midnight.Label)
	}
	for token, want := range map[string]string{
		"primary":     "#a3adff",
		"bg_base":     "#101216",
		"success":     "#75e0b0",
		"destructive": "#ff7f87",
	} {
		if got := midnight.Tokens.Hex(token); got != want {
			t.Errorf("Perrin Midnight %s = %s, want %s", token, got, want)
		}
	}

	oled, ok := builtinTheme("oled-mono")
	if !ok {
		t.Fatal("oled-mono is no longer selectable")
	}
	if got := oled.Tokens.Hex("bg_base"); got != "#000000" {
		t.Errorf("oled-mono bg_base = %s, want #000000", got)
	}
}

// defaultTokenTable is the fully resolved Perrin Midnight palette: the
// contract every renderer and every derived style is judged against.
var defaultTokenTable = map[string]string{
	"primary":   "#a3adff",
	"secondary": "#c9ceff",
	"accent":    "#9db2ff",
	"keyword":   "#c4b5fd",

	"fg_base":        "#eceef6",
	"fg_subtle":      "#c8ccd8",
	"fg_more_subtle": "#8e94a5",
	"fg_most_subtle": "#5b6272",

	"bg_base":          "#101216",
	"bg_most_visible":  "#303540",
	"bg_less_visible":  "#20242d",
	"bg_least_visible": "#171a20",

	"on_primary": "#101216",
	"separator":  "#303540",

	"destructive":         "#ff7f87",
	"destructive_subtle":  "#ffa39b",
	"error":               "#ff747c",
	"warning":             "#f5c77e",
	"warning_subtle":      "#f9d494",
	"attention":           "#ffab82",
	"busy":                "#a3adff",
	"info":                "#92c5f5",
	"info_more_subtle":    "#7fafe2",
	"info_most_subtle":    "#53779d",
	"success":             "#75e0b0",
	"success_more_subtle": "#9bebc8",
	"success_most_subtle": "#4faf89",

	"diff_insert_fg":        "#75e0b0",
	"diff_insert_code_bg":   "#18241f",
	"diff_insert_gutter_bg": "#141d19",
	"diff_delete_fg":        "#ff7f87",
	"diff_delete_code_bg":   "#281c20",
	"diff_delete_gutter_bg": "#21171b",

	"yolo":             "#f5c77e",
	"plan":             "#a3adff",
	"plan_more_subtle": "#6e78b7",

	"button":          "#a3adff",
	"button_subtle":   "#23283a",
	"button_inactive": "#303540",
	"button_hovered":  "#3b4357",

	"ansi_black":          "#101216",
	"ansi_red":            "#ff7f87",
	"ansi_green":          "#75e0b0",
	"ansi_yellow":         "#f5c77e",
	"ansi_blue":           "#a3adff",
	"ansi_magenta":        "#c7a7ff",
	"ansi_cyan":           "#83d9e7",
	"ansi_white":          "#d5d9e5",
	"ansi_bright_black":   "#666d7e",
	"ansi_bright_red":     "#ffa1a4",
	"ansi_bright_green":   "#a0f0c7",
	"ansi_bright_yellow":  "#ffe1a6",
	"ansi_bright_blue":    "#c0c7ff",
	"ansi_bright_magenta": "#ddc3ff",
	"ansi_bright_cyan":    "#a9eef2",
	"ansi_bright_white":   "#f5f6fc",
}

func TestTokenVocabularyHasFortyRolesAndSixteenANSISlots(t *testing.T) {
	if len(tokenSpecs) != 56 {
		t.Fatalf("token vocabulary has %d entries, want 56 (40 roles + 16 ANSI)", len(tokenSpecs))
	}
	seen := make(map[string]bool, len(tokenSpecs))
	for _, s := range tokenSpecs {
		if seen[s.name] {
			t.Errorf("duplicate token %q", s.name)
		}
		seen[s.name] = true
	}
	for i, name := range ansiTokenNames {
		if !seen[name] {
			t.Errorf("ANSI slot %d %q missing from the vocabulary", i, name)
		}
	}
}

func TestDefaultThemeTokenTableIsHexExact(t *testing.T) {
	th, ok := builtinTheme(DefaultThemeName)
	if !ok {
		t.Fatalf("default theme %q is not registered", DefaultThemeName)
	}
	for name, want := range defaultTokenTable {
		if got := th.Tokens.Hex(name); got != want {
			t.Errorf("token %-24s = %s, want %s", name, got, want)
		}
	}
	// Every vocabulary token must be covered by the table: a missing row would
	// silently skip the exact-value check above.
	for _, s := range tokenSpecs {
		if _, ok := defaultTokenTable[s.name]; !ok {
			t.Errorf("token %q has no expected value in the default table", s.name)
		}
	}
	if missing := th.Tokens.missingTokens(); len(missing) != 0 {
		t.Errorf("default theme leaves tokens unset: %v", missing)
	}
}

func TestDefaultThemeOverridesResolvePaletteNames(t *testing.T) {
	th, _ := builtinTheme(DefaultThemeName)
	checks := map[string]string{
		"inline code ink":     hexOf(th.Overrides.InlineCodeFg),
		"inline code fill":    hexOf(th.Overrides.InlineCodeBg),
		"link":                hexOf(th.Overrides.Link),
		"image":               hexOf(th.Overrides.Image),
		"subdued icon":        hexOf(th.Overrides.SubduedIcon),
		"prompt badge ink":    hexOf(th.Overrides.PromptBadgeFg),
		"prompt badge fill":   hexOf(th.Overrides.PromptBadgeBg),
		"prompt dots":         hexOf(th.Overrides.PromptDotsFocused),
		"prompt dots blur":    hexOf(th.Overrides.PromptDotsBlurred),
		"shell border":        hexOf(th.Overrides.ShellBorderFocused),
		"shell border blur":   hexOf(th.Overrides.ShellBorderBlurred),
		"shell prompt":        hexOf(th.Overrides.ShellPrompt),
		"syntax preproc":      hexOf(th.Overrides.Syntax.CommentPreproc),
		"syntax keyword res":  hexOf(th.Overrides.Syntax.KeywordReserved),
		"syntax keyword type": hexOf(th.Overrides.Syntax.KeywordType),
		"syntax operator":     hexOf(th.Overrides.Syntax.Operator),
		"syntax name tag":     hexOf(th.Overrides.Syntax.NameTag),
		"syntax name attr":    hexOf(th.Overrides.Syntax.NameAttribute),
		"syntax name class":   hexOf(th.Overrides.Syntax.NameClass),
		"syntax string":       hexOf(th.Overrides.Syntax.LiteralString),
	}
	want := map[string]string{
		"inline code ink":     "#ff7f87",
		"inline code fill":    "#20242d",
		"link":                "#92c5f5",
		"image":               "#9db2ff",
		"subdued icon":        "#5b6272",
		"prompt badge ink":    "#101216",
		"prompt badge fill":   "#a3adff",
		"prompt dots":         "#a3adff",
		"prompt dots blur":    "#303540",
		"shell border":        "#a3adff",
		"shell border blur":   "#303540",
		"shell prompt":        "#9db2ff",
		"syntax preproc":      "#9db2ff",
		"syntax keyword res":  "#c4b5fd",
		"syntax keyword type": "#7fafe2",
		"syntax operator":     "#c8ccd8",
		"syntax name tag":     "#c9ceff",
		"syntax name attr":    "#7fafe2",
		"syntax name class":   "#a3adff",
		"syntax string":       "#f9d494",
	}
	for name, got := range checks {
		if got != want[name] {
			t.Errorf("%s = %s, want %s", name, got, want[name])
		}
	}
}

func TestBuiltinThemesLoadAndDefineEveryToken(t *testing.T) {
	want := []struct {
		name    string
		label   string
		light   bool
		primary string
		bgBase  string
	}{
		{"perrin-midnight", "Perrin Midnight", false, "#a3adff", "#101216"},
		{"oled-mono", "OLED Mono", false, "#ffffff", "#000000"},
		{"gruvbox-dark", "Gruvbox Dark", false, "#fabd2f", "#282828"},
		{"keanu", "Keanu", false, "#00ff41", "#000000"},
		{"rose-pine", "Rosé Pine", false, "#c4a7e7", "#191724"},
		{"rose-pine-moon", "Rosé Pine Moon", false, "#c4a7e7", "#232136"},
		{"oled-gold", "OLED Black & Yellow", false, "#ffd60a", "#000000"},
		{"oled-amber", "OLED Phosphor Amber", false, "#ffb000", "#000000"},
		{"rose-pine-dawn", "Rosé Pine Dawn", true, "#907aa9", "#faf4ed"},
	}
	if len(builtinThemeDefs) != len(want) {
		t.Fatalf("built-in theme count = %d, want %d", len(builtinThemeDefs), len(want))
	}
	for i, w := range want {
		def := builtinThemeDefs[i]
		if def.name != w.name {
			t.Errorf("built-in %d = %q, want %q", i, def.name, w.name)
		}
		th, ok := builtinTheme(w.name)
		if !ok {
			t.Fatalf("theme %q not found", w.name)
		}
		if th.Label != w.label {
			t.Errorf("%s label = %q, want %q", w.name, th.Label, w.label)
		}
		if th.Light != w.light {
			t.Errorf("%s light = %v, want %v", w.name, th.Light, w.light)
		}
		if got := th.Tokens.Hex("primary"); got != w.primary {
			t.Errorf("%s primary = %s, want %s", w.name, got, w.primary)
		}
		if got := th.Tokens.Hex("bg_base"); got != w.bgBase {
			t.Errorf("%s bg_base = %s, want %s", w.name, got, w.bgBase)
		}
		if missing := th.Tokens.missingTokens(); len(missing) != 0 {
			t.Errorf("%s leaves tokens unset: %v", w.name, missing)
		}
		for _, token := range []string{"diff_insert_code_bg", "diff_insert_gutter_bg", "diff_delete_code_bg", "diff_delete_gutter_bg"} {
			if th.Tokens.Hex(token) == "" {
				t.Errorf("%s has no %s", w.name, token)
			}
		}
	}
}

func TestBuiltinSpotTokensMatchVisualSpec(t *testing.T) {
	cases := []struct {
		theme string
		token string
		want  string
	}{
		{"gruvbox-dark", "fg_base", "#ebdbb2"},
		{"gruvbox-dark", "button_hovered", "#928374"},
		{"gruvbox-dark", "ansi_bright_cyan", "#8ec07c"},
		{"keanu", "keyword", "#c8ff4d"},
		{"keanu", "separator", "#183c22"},
		{"keanu", "ansi_black", "#0e2415"},
		{"rose-pine", "secondary", "#ebbcba"},
		{"rose-pine", "diff_insert_fg", "#31748f"},
		{"rose-pine", "info_most_subtle", "#46596d"},
		{"rose-pine-moon", "fg_most_subtle", "#56526e"},
		{"rose-pine-moon", "button_hovered", "#e7adb1"},
		{"rose-pine-dawn", "fg_base", "#464261"},
		{"rose-pine-dawn", "plan_more_subtle", "#cecacd"},
		{"rose-pine-dawn", "ansi_bright_white", "#464261"},
	}
	for _, tc := range cases {
		th, ok := builtinTheme(tc.theme)
		if !ok {
			t.Fatalf("theme %q not found", tc.theme)
		}
		if got := th.Tokens.Hex(tc.token); got != tc.want {
			t.Errorf("%s %s = %s, want %s", tc.theme, tc.token, got, tc.want)
		}
	}
}

func TestThemeNameMatchingIsCaseInsensitiveWithAlias(t *testing.T) {
	for _, name := range []string{DefaultThemeName, "PERRIN-MIDNIGHT", " perrin-midnight ", "perrin-dark", "perrin", "charm"} {
		th, err := ResolveTheme(name)
		if err != nil {
			t.Fatalf("ResolveTheme(%q): %v", name, err)
		}
		if th.Name != DefaultThemeName {
			t.Errorf("ResolveTheme(%q) = %q, want %q", name, th.Name, DefaultThemeName)
		}
	}
	for _, name := range []string{OLEDMonoThemeName, "OLED-MONO"} {
		th, err := ResolveTheme(name)
		if err != nil {
			t.Fatalf("ResolveTheme(%q): %v", name, err)
		}
		if th.Name != OLEDMonoThemeName {
			t.Errorf("ResolveTheme(%q) = %q, want %q", name, th.Name, OLEDMonoThemeName)
		}
	}
	if _, err := ResolveTheme("no-such-theme"); err == nil {
		t.Fatal("unknown theme resolved without an error")
	}
}

func TestThemeCatalogListsBuiltinsInOrder(t *testing.T) {
	catalog := ThemeCatalog()
	if len(catalog) < len(builtinThemeDefs) {
		t.Fatalf("catalog has %d entries, want at least %d", len(catalog), len(builtinThemeDefs))
	}
	for i, def := range builtinThemeDefs {
		if catalog[i].Name != def.name || catalog[i].Label != def.label || catalog[i].Light != def.light {
			t.Errorf("catalog[%d] = %+v, want %s/%s/light=%v", i, catalog[i], def.name, def.label, def.light)
		}
	}
}

func TestColorSpecAcceptsEveryThemeSpelling(t *testing.T) {
	cases := map[string]string{
		"#6B50FF":   "#6b50ff",
		"#abc":      "#aabbcc",
		"#ABCD":     "#aabbcc", // alpha is flattened
		"#11223344": "#112233",
		"Charple":   "#6b50ff",
		"  smoke ":  "#bfbcc8",
		"9":         "", // ANSI index: no hex form, but must parse
		"255":       "",
	}
	for spec, want := range cases {
		c, err := parseColorSpec(spec)
		if err != nil {
			t.Fatalf("parseColorSpec(%q): %v", spec, err)
		}
		if want != "" && hexOf(c) != want {
			t.Errorf("parseColorSpec(%q) = %s, want %s", spec, hexOf(c), want)
		}
	}
	for _, bad := range []string{"", "#12", "#gggggg", "#12345", "300", "-1", "NoSuchColour"} {
		if _, err := parseColorSpec(bad); err == nil {
			t.Errorf("parseColorSpec(%q) accepted a malformed colour", bad)
		}
	}
}

func TestDialogStylesFollowThemeRebuild(t *testing.T) {
	restoreTheme(t)
	if _, err := ActivateTheme(LightThemeName); err != nil {
		t.Fatalf("activate light theme: %v", err)
	}
	if got := hexOf(colorBg); got != "#faf4ed" {
		t.Fatalf("colorBg after switch = %s, want dawn bg_base", got)
	}
	if got := hexOf(statusBarStyle.GetBackground()); got != "#f2e9e1" {
		t.Errorf("status bar background = %s, want dawn bg_least_visible", got)
	}
	if got := hexOf(inputBoxStyle.GetBorderTopForeground()); got != "#907aa9" {
		t.Errorf("focused input border = %s, want dawn primary", got)
	}
	if got := hexOf(shimmerTierStyles[0].GetForeground()); got != "#9893a5" {
		t.Errorf("shimmer dim tier = %s, want dawn fg_most_subtle", got)
	}
	if got := hexOf(shimmerTierStyles[2].GetForeground()); got != "#56949f" {
		t.Errorf("shimmer bright tier = %s, want dawn accent", got)
	}
	// And back: the default must be exactly the authored default again.
	if _, err := ActivateTheme(DefaultThemeName); err != nil {
		t.Fatalf("activate default theme: %v", err)
	}
	if got := hexOf(colorBg); got != "#101216" {
		t.Errorf("colorBg restored = %s, want default bg_base", got)
	}
}

// restoreTheme re-installs the default theme after a test that switches it.
func restoreTheme(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		if _, err := ActivateTheme(DefaultThemeName); err != nil {
			t.Errorf("restore default theme: %v", err)
		}
	})
}

func TestOLEDMonoPaletteIsStrictlyMonochrome(t *testing.T) {
	th, ok := builtinTheme("oled-mono")
	if !ok {
		t.Fatal("oled-mono missing")
	}
	for _, spec := range tokenSpecs {
		hx := th.Tokens.Hex(spec.name)
		if len(hx) != 7 || hx[0] != '#' {
			t.Fatalf("%s invalid hex %q", spec.name, hx)
		}
		v, err := strconv.ParseUint(hx[1:], 16, 32)
		if err != nil {
			t.Fatalf("%s parse %q: %v", spec.name, hx, err)
		}
		r, g, b := int((v>>16)&0xff), int((v>>8)&0xff), int(v&0xff)
		spread := max(r, g, b) - min(r, g, b)
		if spread > 16 {
			t.Errorf("oled-mono token %s = %s has chromatic spread %d > 16", spec.name, hx, spread)
		}
	}
}
