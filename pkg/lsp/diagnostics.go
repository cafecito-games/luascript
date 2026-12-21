package lsp

import (
	"fmt"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

type location struct {
	URI   string         `json:"uri"`
	Range analysis.Range `json:"range"`
}

type relatedInformation struct {
	Location location `json:"location"`
	Message  string   `json:"message"`
}

// diagnosticWithRelated is a diagnostic of the analysis with the related
// locations that only the transport can write, because they need the URI.
type diagnosticWithRelated struct {
	analysis.Diagnostic
	RelatedInformation []relatedInformation `json:"relatedInformation"`
}

// publishDiagnostics computes the diagnostics of a snapshot and queues
// their publication, which the writer drops if the document has moved on.
// A pass that fails publishes nothing, so no partial set is ever shown.
func (session *session) publishDiagnostics(due *snapshot) {
	defer func() {
		if recovered := recover(); recovered != nil {
			session.failDiagnostics(due, fmt.Errorf("the pass panicked: %v", recovered))
		}
	}()
	diagnostics, err := session.diagnose(due)
	if due.current.Err() != nil {
		// The document moved on while the pass was computed, so it could
		// not be published anyway.
		return
	}
	if err != nil {
		session.failDiagnostics(due, err)
		return
	}
	if analyzed := session.server.hooks.analyzed; analyzed != nil {
		analyzed(due.key.uri, due.key.version)
	}
	payload, err := session.encodeDiagnostics(due, diagnostics)
	if err != nil {
		session.failDiagnostics(due, err)
		return
	}
	session.outbox.send(outgoing{payload: payload, snapshot: due})
}

func (session *session) failDiagnostics(due *snapshot, err error) {
	text := fmt.Sprintf("diagnostics of %q failed: %v", due.key.uri, err)
	session.server.log.printf("%s", text)
	if session.isCurrent(due) {
		session.showError(text)
	}
}

// diagnose returns the ordered diagnostics of a snapshot. Every source of
// diagnostics for a document is merged here.
func (session *session) diagnose(due *snapshot) ([]analysis.Diagnostic, error) {
	diagnosis, err := due.analyze()
	if err != nil {
		return nil, err
	}
	if diagnosis.View == nil || !session.server.contributes(func(contributor Contributor) bool { return contributor.Diagnostics != nil }) {
		return diagnosis.Diagnostics, nil
	}
	contributed, err := session.contributedDiagnostics(due, diagnosis.View)
	if err != nil {
		return nil, err
	}
	return analysis.MergeDiagnostics(append([][]analysis.Diagnostic{diagnosis.Diagnostics}, contributed...)...), nil
}

// encodeDiagnostics encodes the publication of a diagnostic set, shortened
// to the count and byte limits of the session. A shortened set keeps its
// first diagnostics in published order and says which limit cut it.
func (session *session) encodeDiagnostics(due *snapshot, diagnostics []analysis.Diagnostic) ([]byte, error) {
	related := session.clientSettings().relatedInformation
	kept := len(diagnostics)
	var cut []analysis.Diagnostic
	if kept > session.limits.MaxDiagnostics {
		kept = session.limits.MaxDiagnostics - 1
		cut = []analysis.Diagnostic{limitDiagnostic(LimitDiagnostics, session.limits.MaxDiagnostics)}
	}
	for {
		published := diagnostics
		if cut != nil {
			published = analysis.MergeDiagnostics(diagnostics[:kept], cut)
		}
		version := due.key.version
		params := publishDiagnosticsParams{URI: due.key.uri, Version: &version, Diagnostics: make([]any, len(published))}
		for index, diagnostic := range published {
			params.Diagnostics[index] = protocolDiagnostic(due.key.uri, diagnostic, related)
		}
		payload, err := encodeNotification(methodPublishDiagnostics, params)
		if err != nil {
			return nil, err
		}
		if len(payload) <= session.limits.MaxResultBytes {
			return payload, nil
		}
		if kept == 0 {
			return nil, fmt.Errorf("the publication is %d bytes without a single finding, over the limit of %d bytes",
				len(payload), session.limits.MaxResultBytes)
		}
		kept /= 2
		cut = []analysis.Diagnostic{limitDiagnostic(LimitDiagnosticBytes, session.limits.MaxResultBytes)}
	}
}

// protocolDiagnostic returns the value to encode for one diagnostic: the
// diagnostic itself, so that its encoding is the one the analysis defines,
// extended with related locations when it has some and the client reads
// them.
func protocolDiagnostic(uri string, diagnostic analysis.Diagnostic, related bool) any {
	if !related || len(diagnostic.Related) == 0 {
		return diagnostic
	}
	extended := diagnosticWithRelated{Diagnostic: diagnostic, RelatedInformation: make([]relatedInformation, len(diagnostic.Related))}
	for index, place := range diagnostic.Related {
		extended.RelatedInformation[index] = relatedInformation{Location: location{URI: uri, Range: place.Range}, Message: place.Message}
	}
	return extended
}

// limitDiagnostic is the analysis-limit warning for a bound of the server,
// in the form the analysis reports its own exhausted budgets.
func limitDiagnostic(limit analysis.SemanticLimit, maximum int) analysis.Diagnostic {
	return analysis.Diagnostic{
		Severity: analysis.SeverityWarning,
		Code:     analysis.CodeAnalysisLimit,
		Source:   analysis.DiagnosticSource,
		Message:  fmt.Sprintf("diagnostics are incomplete: the %s budget of %d is exhausted", limit, maximum),
		Data:     analysis.ExhaustedLimitData{Limit: limit, Maximum: maximum},
	}
}
