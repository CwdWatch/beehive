package core

import (
 "path/filepath"
 "strings"
)

type HarnessDigestContext struct {
 GlobalDir string
 LocalDir *string
 Group *GroupLookup
 IncludeIPython bool
 IncludeShellExamples bool
 IncludeRefine bool
}
type HarnessDigestRender struct { Digest string; StateFingerprint string }
type HarnessDigestInputs struct { Context HarnessDigestContext; Terms HarnessQueryTerms }
type LatestContextDigest struct { Timestamp int64; Digest string; StateFingerprint *string }

func DigestQueryTerms(goalObjective *string, recentTextsNewestFirst []string) HarnessQueryTerms {
 terms:=HarnessQueryTerms{}
 add:=func(text string, weight float64) { for _, raw:=range HarnessQueryTermsFromText(text) { if len(terms)>=48 { if _,ok:=terms[raw]; !ok{return} }; if _,ok:=terms[raw]; !ok {terms[raw]=weight} } }
 if goalObjective!=nil {add(*goalObjective,3)}
 weight:=2.0
 for i,text:=range recentTextsNewestFirst {if i>=4 {break}; add(text,weight); weight-=.5; if weight<1 {weight=1}}
 return terms
}
func HarnessDigestText(context *HarnessDigestContext, terms HarnessQueryTerms) string { return renderDigestWithFingerprint(context,terms).Digest }
func renderDigestWithFingerprint(context *HarnessDigestContext, terms HarnessQueryTerms) HarnessDigestRender {
	global := LoadHarnessState(context.GlobalDir, HarnessScopeGlobal)
	var local *HarnessState
	if context.LocalDir != nil {
		state := LoadHarnessState(*context.LocalDir, HarnessScopeLocal)
		local = &state
	}
	var groupState *HarnessState
	groupName := ""
	if context.Group != nil {
		if group, ok := context.Group.Resolve(); ok {
			state := LoadHarnessState(group.Dir, HarnessScopeGroup)
			groupState = &state
			groupName = group.Name
		}
	}
	merged := MergeHarnessStates(&global, groupState, local)
	ipython, shell, refine := context.IncludeIPython, context.IncludeShellExamples, context.IncludeRefine
	options := HarnessStatePromptOptions{
		IncludeIPythonExamples: &ipython,
		IncludeShellExamples:   &shell,
		IncludeRefineExamples:  &refine,
		QueryTerms:             terms,
	}
	if groupName != "" {
		options.GroupName = &groupName
	}
	digest := FormatHarnessStateForPrompt(&merged, options)
	return HarnessDigestRender{digest, HarnessDigestFingerprint(&merged, HarnessDigestRenderFlags{ipython, shell, refine})}
}
func (i *HarnessDigestInputs) Render() string {return i.RenderWithFingerprint().Digest}
func (i *HarnessDigestInputs) RenderWithFingerprint() HarnessDigestRender {return renderDigestWithFingerprint(&i.Context,i.Terms)}
func HarnessDigestMessageText(digest string) string {return HARNESS_DIGEST_PREFIX+digest+HARNESS_DIGEST_SUFFIX}
func SessionArtifactDirForLog(log string) string { id:=filepath.Base(log); id=strings.TrimSuffix(id,filepath.Ext(id)); return filepath.Join(filepath.Dir(filepath.Dir(log)),"session-artifacts",id) }
func LocalHarnessDirForLog(log string) string {return filepath.Join(SessionArtifactDirForLog(log),HARNESS_STATE_DIR_NAME)}
