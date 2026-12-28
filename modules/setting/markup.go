// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"regexp"
	"strings"

	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"
)

// ExternalMarkupRenderers represents the external markup renderers
var (
	ExternalMarkupRenderers    []*MarkupRenderer
	ExternalSanitizerRules     []MarkupSanitizerRule
	MermaidMaxSourceCharacters int
)

const (
	RenderContentModeSanitized   = "sanitized"
	RenderContentModeNoSanitizer = "no-sanitizer"
	RenderContentModeIframe      = "iframe"
)

type MarkdownRenderOptions struct {
	NewLineHardBreak  bool
	ShortIssuePattern bool // Actually it is a "markup" option because it is used in "post processor"
}

type MarkdownMathCodeBlockOptions struct {
	ParseInlineDollar        bool
	ParseInlineParentheses   bool
	ParseBlockDollar         bool
	ParseBlockSquareBrackets bool
}

// Markdown settings
var Markdown = struct {
	RenderOptionsComment  MarkdownRenderOptions `ini:"-"`
	RenderOptionsWiki     MarkdownRenderOptions `ini:"-"`
	RenderOptionsRepoFile MarkdownRenderOptions `ini:"-"`

	// Comma separated list of custom URL-Schemes that are allowed as links when rendering Markdown
	// for example git,magnet,ftp (more at https://en.wikipedia.org/wiki/List_of_URI_schemes)
	// URLs starting with http and https are always displayed, whatever is put in this entry.
	// If this entry is empty, all URL schemes are allowed.
	CustomURLSchemes []string `ini:"CUSTOM_URL_SCHEMES"` // Actually it is a "markup" option because it is used in "post processor"
	FileNamePatterns []string `ini:"-"`

	// Enables math inline and block detection
	EnableMath bool

	// Enable delimiters for math code block detection. Set to "none" to disable all,
	// or use comma separated list: inline-dollar, inline-parentheses, block-dollar, block-square-brackets
	// Defaults to "inline-dollar,block-dollar" to follow GitHub's behavior.
	MathCodeBlockDetection []string
	MathCodeBlockOptions   MarkdownMathCodeBlockOptions `ini:"-"`
}{
	EnableMath:       true,
	FileNamePatterns: []string{"*.md"},
}

// MarkupRenderer defines the external parser configured in ini
type MarkupRenderer struct {
	MarkupName           string
	Command              string
	FilePatterns         []string
	IsInputFile          bool
	NeedPostProcess      bool
	MarkupSanitizerRules []MarkupSanitizerRule
	RenderContentMode    string
	RenderContentSandbox string
}

// MarkupSanitizerRule defines the policy for whitelisting attributes on
// certain elements.
type MarkupSanitizerRule struct {
	// Allow images with "data:" URIs
	AllowDataURIImages bool `ini:"ALLOW_DATA_URI_IMAGES"`

	// The following keys can appear once to define a sanitation policy rule.
	// This section can appear multiple times by adding a unique alphanumeric suffix to define multiple rules.
	// e.g., [markup.sanitizer.1] -> [markup.sanitizer.2] -> [markup.sanitizer.TeX]
	Element   string `example:"span"`
	AllowAttr string `example:"class"`
	Regexp    string `example:"^(info|warning|error)$"`
}

var defaultMarkdown = Markdown

func loadMarkupFrom(rootCfg ConfigProvider) {
	Markdown = defaultMarkdown
	mustMapSetting(rootCfg, "markdown", &Markdown)

	const none = "none"

	const renderOptionShortIssuePattern = "short-issue-pattern"
	const renderOptionNewLineHardBreak = "new-line-hard-break"
	opts := struct {
		// Customize render options for different contexts. Set to "none" to disable the defaults, or use comma separated list:
		// * short-issue-pattern: recognized "#123" issue reference and render it as a link to the issue
		// * new-line-hard-break: render soft line breaks as hard line breaks, which means a single newline character between
		//   paragraphs will cause a line break and adding trailing whitespace to paragraphs is not
		//   necessary to force a line break.
		RenderOptionsComment  []string
		RenderOptionsWiki     []string
		RenderOptionsRepoFile []string

		// List of file extensions that should be rendered/edited as Markdown
		// Separate the extensions with a comma. To render files without any extension as markdown, just put a comma
		FileExtensions []string
	}{
		FileExtensions:       []string{".md", ".markdown", ".mdown", ".mkd", ".livemd"},
		RenderOptionsComment: []string{renderOptionShortIssuePattern, renderOptionNewLineHardBreak},
		RenderOptionsWiki:    []string{renderOptionShortIssuePattern},
	}
	mustMapSetting(rootCfg, "markdown", &opts)
	Markdown.FileNamePatterns = fileExtensionsToPatterns("markdown", opts.FileExtensions)

	parseMarkdownRenderOptions := func(key string, options []string) (ret MarkdownRenderOptions) {
		for _, opt := range options {
			switch opt {
			case renderOptionShortIssuePattern:
				ret.ShortIssuePattern = true
			case renderOptionNewLineHardBreak:
				ret.NewLineHardBreak = true
			case none:
				ret = MarkdownRenderOptions{}
			case "":
			default:
				LogStartupProblem(1, log.ERROR, "Unknown markdown render option in %s: %s", key, opt)
			}
		}
		return ret
	}
	Markdown.RenderOptionsComment = parseMarkdownRenderOptions("RENDER_OPTIONS_COMMENT", opts.RenderOptionsComment)
	Markdown.RenderOptionsWiki = parseMarkdownRenderOptions("RENDER_OPTIONS_WIKI", opts.RenderOptionsWiki)
	Markdown.RenderOptionsRepoFile = parseMarkdownRenderOptions("RENDER_OPTIONS_REPO_FILE", opts.RenderOptionsRepoFile)

	const mathCodeInlineDollar = "inline-dollar"
	const mathCodeInlineParentheses = "inline-parentheses"
	const mathCodeBlockDollar = "block-dollar"
	const mathCodeBlockSquareBrackets = "block-square-brackets"
	Markdown.MathCodeBlockDetection = util.IfEmpty(Markdown.MathCodeBlockDetection, []string{mathCodeInlineDollar, mathCodeBlockDollar})
	Markdown.MathCodeBlockOptions = MarkdownMathCodeBlockOptions{}
	for _, s := range Markdown.MathCodeBlockDetection {
		switch s {
		case mathCodeInlineDollar:
			Markdown.MathCodeBlockOptions.ParseInlineDollar = true
		case mathCodeInlineParentheses:
			Markdown.MathCodeBlockOptions.ParseInlineParentheses = true
		case mathCodeBlockDollar:
			Markdown.MathCodeBlockOptions.ParseBlockDollar = true
		case mathCodeBlockSquareBrackets:
			Markdown.MathCodeBlockOptions.ParseBlockSquareBrackets = true
		case none:
			Markdown.MathCodeBlockOptions = MarkdownMathCodeBlockOptions{}
		case "":
		default:
			LogStartupProblem(1, log.ERROR, "Unknown math code block detection option: %s", s)
		}
	}

	markupOpts := struct {
		// Set the maximum number of characters in a mermaid source. (Set to -1 to disable limits)
		MermaidMaxSourceCharacters int
	}{50000}
	mustMapSetting(rootCfg, "markup", &markupOpts)
	MermaidMaxSourceCharacters = markupOpts.MermaidMaxSourceCharacters
	ExternalMarkupRenderers = make([]*MarkupRenderer, 0, 10)
	ExternalSanitizerRules = make([]MarkupSanitizerRule, 0, 10)

	for _, sec := range rootCfg.Section("markup").ChildSections() {
		name := strings.TrimPrefix(sec.Name(), "markup.")
		if name == "" {
			LogStartupProblem(1, log.WARN, "name is empty, markup %s ignored", sec.Name())
			continue
		}

		if name == "sanitizer" || strings.HasPrefix(name, "sanitizer.") {
			newMarkupSanitizer(name, sec)
		} else {
			newMarkupRenderer(name, sec)
		}
	}
}

func newMarkupSanitizer(name string, sec ConfigSection) {
	declareOptionsOf(sec, &MarkupSanitizerRule{})
	rule, ok := createMarkupSanitizerRule(name, sec)
	if ok {
		if after, found := strings.CutPrefix(name, "sanitizer."); found {
			names := strings.SplitN(after, ".", 2)
			name = names[0]
		}
		for _, renderer := range ExternalMarkupRenderers {
			if name == renderer.MarkupName {
				renderer.MarkupSanitizerRules = append(renderer.MarkupSanitizerRules, rule)
				return
			}
		}
		ExternalSanitizerRules = append(ExternalSanitizerRules, rule)
	}
}

func createMarkupSanitizerRule(name string, sec ConfigSection) (MarkupSanitizerRule, bool) {
	var rule MarkupSanitizerRule

	ok := false
	if sec.HasKey("ALLOW_DATA_URI_IMAGES") {
		rule.AllowDataURIImages = sec.Key("ALLOW_DATA_URI_IMAGES").MustBool(false)
		ok = true
	}

	if sec.HasKey("ELEMENT") || sec.HasKey("ALLOW_ATTR") {
		rule.Element = sec.Key("ELEMENT").Value()
		rule.AllowAttr = sec.Key("ALLOW_ATTR").Value()

		if rule.Element == "" || rule.AllowAttr == "" {
			LogStartupProblem(1, log.ERROR, "Missing required values from markup.%s. Must have ELEMENT and ALLOW_ATTR defined!", name)
			return rule, false
		}

		regexpStr := sec.Key("REGEXP").Value()
		if regexpStr != "" {
			hasPrefix := strings.HasPrefix(regexpStr, "^")
			hasSuffix := strings.HasSuffix(regexpStr, "$")
			if !hasPrefix || !hasSuffix {
				LogStartupProblem(1, log.ERROR, "In markup.%s: REGEXP must start with ^ and end with $ to be strict", name)
				// to avoid breaking existing user configurations and satisfy the strict requirement in addSanitizerRules
				if !hasPrefix {
					regexpStr = "^.*" + regexpStr
				}
				if !hasSuffix {
					regexpStr += ".*$"
				}
			}
			_, err := regexp.Compile(regexpStr)
			if err != nil {
				LogStartupProblem(1, log.ERROR, "In markup.%s: REGEXP (%s) failed to compile: %v", name, regexpStr, err)
				return rule, false
			}
			rule.Regexp = regexpStr
		}

		ok = true
	}

	if !ok {
		LogStartupProblem(1, log.ERROR, "Missing required keys from markup.%s. Must have ELEMENT and ALLOW_ATTR or ALLOW_DATA_URI_IMAGES defined!", name)
		return rule, false
	}

	return rule, true
}

func fileExtensionsToPatterns(sectionName string, extensions []string) []string {
	patterns := make([]string, 0, len(extensions))
	for _, extension := range extensions {
		if !globalVars().extensionReg.MatchString(extension) {
			LogStartupProblem(1, log.WARN, "Config section %s file extension %s is invalid. Extension ignored", sectionName, extension)
		} else {
			patterns = append(patterns, "*"+extension)
		}
	}
	return patterns
}

// MarkupRenderDefaultSandbox only contains a safe set of "sandbox allow" values, it is used to protect users from XSS attack,
// DO NOT USE "allow-same-origin" by default: if there is XSS in rendered content, same-origin makes the frame page can access parent window and send requests with user's credentials.
const MarkupRenderDefaultSandbox = "allow-scripts allow-forms allow-modals allow-popups allow-downloads"

func newMarkupRenderer(name string, sec ConfigSection) {
	opts := struct {
		Enabled bool

		// List of file extensions that should be rendered by an external command
		FileExtensions []string `example:".adoc,.asciidoc"`

		// External command to render all matching extensions
		// The command can potentially render untrusted or malicious input, which might include arbitrary imports of other files depending on the format.
		// Importing other files and other possibly dangerous features should be disabled in the command.
		RenderCommand string `example:"\"asciidoc --safe-mode=secure --out-file=- -\""`

		// Whether Gitea should write the content into a local temp file for the render command's input.
		// * false: the content will be passed via STDIN to the command.
		// * true: write the content into a local temp file, and pass the temp filename as argument to the command.
		IsInputFile bool

		// How the content will be rendered.
		// * sanitized: Sanitize the content and render it inside current page, default to only allow a few HTML tags and attributes. Customized sanitizer rules can be defined in [markup.sanitizer.*] .
		// * no-sanitizer: Disable the sanitizer and render the content inside current page. It's **insecure** and may lead to XSS attack if the content contains malicious code.
		// * iframe: Render the content in a separate standalone page and embed it into current page by iframe. The iframe is in sandbox mode with same-origin disabled, and the JS code are safely isolated from parent page.
		RenderContentMode string `enum:"sanitized,no-sanitizer,iframe"`

		// The sandbox applied to the Content-Security-Policy for the rendered content when RENDER_CONTENT_MODE is `iframe`.
		// It defaults to a safe set of "allow-*" restrictions (space separated).
		// You can also set it by your requirements or use "disabled" to disable the sandbox completely.
		// When set it, make sure there is no security risk:
		// * PDF-only content: generally safe to use "disabled", and it needs to be "disabled" because PDF only renders with no sandbox.
		// * HTML content with JS: do not set "allow-same-origin" unless the "RENDER_COMMAND" can guarantee there is no XSS.
		RenderContentSandbox string `example:""`

		// Whether post-process the rendered HTML content, including:
		// resolve relative links and image sources, recognizing issue/commit references, escaping invisible characters,
		// mentioning users, rendering permlink code blocks, replacing emoji shorthands, etc.
		// By default, this is true when RENDER_CONTENT_MODE is `sanitized`, otherwise false.
		NeedPostProcess optional.Option[bool] `example:"false"`
	}{
		RenderContentMode:    RenderContentModeSanitized,
		RenderContentSandbox: MarkupRenderDefaultSandbox,
	}
	sec.MapTo(&opts)
	if !opts.Enabled {
		return
	}

	fileNamePatterns := fileExtensionsToPatterns(name, opts.FileExtensions)
	if len(fileNamePatterns) == 0 {
		LogStartupProblem(1, log.WARN, "Config section %s file extension is empty, markup render is ignored", name)
		return
	}

	if opts.RenderCommand == "" {
		LogStartupProblem(1, log.WARN, "RENDER_COMMAND is empty, markup %s ignored", name)
		return
	}

	if sec.HasKey("DISABLE_SANITIZER") {
		// don't apply it, otherwise the output of the renderer would become unsafe by an upgrade
		LogStartupProblem(1, log.ERROR, "Removed: config option `[%s].DISABLE_SANITIZER` present but it has no effect, please use `RENDER_CONTENT_MODE = %s` instead", sec.Name(), RenderContentModeNoSanitizer)
	}

	renderContentSandbox := util.Iif(opts.RenderContentSandbox == "disabled", "", opts.RenderContentSandbox)

	ExternalMarkupRenderers = append(ExternalMarkupRenderers, &MarkupRenderer{
		MarkupName:   name,
		FilePatterns: fileNamePatterns,
		Command:      opts.RenderCommand,
		IsInputFile:  opts.IsInputFile,

		RenderContentMode:    opts.RenderContentMode,
		RenderContentSandbox: renderContentSandbox,

		// if no sanitizer is needed, no post process is needed
		NeedPostProcess: opts.NeedPostProcess.ValueOrDefault(opts.RenderContentMode == RenderContentModeSanitized),
	})
}
