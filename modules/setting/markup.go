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

	CustomURLSchemes []string `ini:"CUSTOM_URL_SCHEMES"` // Actually it is a "markup" option because it is used in "post processor"
	FileNamePatterns []string `ini:"-"`

	EnableMath             bool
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
	Element            string
	AllowAttr          string
	Regexp             string
	AllowDataURIImages bool
}

var defaultMarkdown = Markdown

func loadMarkupFrom(rootCfg ConfigProvider) {
	Markdown = defaultMarkdown
	mustMapSetting(rootCfg, "markdown", &Markdown)

	const none = "none"

	const renderOptionShortIssuePattern = "short-issue-pattern"
	const renderOptionNewLineHardBreak = "new-line-hard-break"
	opts := struct {
		FileExtensions        []string
		RenderOptionsComment  []string
		RenderOptionsWiki     []string
		RenderOptionsRepoFile []string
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

	markupOpts := struct{ MermaidMaxSourceCharacters int }{50000}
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
	declareOptions(sec, "ALLOW_DATA_URI_IMAGES", "ELEMENT", "ALLOW_ATTR", "REGEXP")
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
		Enabled              bool
		FileExtensions       []string
		RenderCommand        string
		RenderContentMode    string
		RenderContentSandbox string
		IsInputFile          bool
		NeedPostProcess      optional.Option[bool]
	}{
		RenderContentMode:    RenderContentModeSanitized,
		RenderContentSandbox: MarkupRenderDefaultSandbox,
	}
	if err := sec.MapTo(&opts); err != nil {
		log.Fatal("Failed to map [%s] settings: %v", sec.Name(), err)
	}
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

	renderContentMode := opts.RenderContentMode
	if renderContentMode != RenderContentModeSanitized &&
		renderContentMode != RenderContentModeNoSanitizer &&
		renderContentMode != RenderContentModeIframe {
		LogStartupProblem(1, log.ERROR, "invalid RENDER_CONTENT_MODE: %q, default to %q", renderContentMode, RenderContentModeSanitized)
		renderContentMode = RenderContentModeSanitized
	}

	renderContentSandbox := util.Iif(opts.RenderContentSandbox == "disabled", "", opts.RenderContentSandbox)

	ExternalMarkupRenderers = append(ExternalMarkupRenderers, &MarkupRenderer{
		MarkupName:   name,
		FilePatterns: fileNamePatterns,
		Command:      opts.RenderCommand,
		IsInputFile:  opts.IsInputFile,

		RenderContentMode:    renderContentMode,
		RenderContentSandbox: renderContentSandbox,

		// if no sanitizer is needed, no post process is needed
		NeedPostProcess: opts.NeedPostProcess.ValueOrDefault(renderContentMode == RenderContentModeSanitized),
	})
}
