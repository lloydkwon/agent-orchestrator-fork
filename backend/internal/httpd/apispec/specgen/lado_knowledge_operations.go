package specgen

// LADO fork: the knowledge archive, merge, confirm and gardener routes (issue
// #113, docs/LJY-PRD/adr/0017-knowledge-archive-and-gardener.md). Their
// schema names join schemaNames here, as lado_operations.go does.

import (
	"net/http"

	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
)

func init() {
	for defaultName, clean := range ladoKnowledgeGardenSchemaNames {
		schemaNames[defaultName] = clean
	}
}

var ladoKnowledgeGardenSchemaNames = map[string]string{
	"ControllersArchiveLadoKnowledgeNoteRequest":        "ArchiveLadoKnowledgeNoteRequest",
	"ControllersLadoKnowledgeRevisionRequest":           "LadoKnowledgeRevisionRequest",
	"ControllersLadoKnowledgeRevisionRefBody":           "LadoKnowledgeRevisionRefBody",
	"ControllersMergeLadoKnowledgeNotesRequest":         "MergeLadoKnowledgeNotesRequest",
	"ControllersSubmitLadoKnowledgeGardenReportRequest": "SubmitLadoKnowledgeGardenReportRequest",
	"ControllersRestoreLadoKnowledgeArchiveRequest":     "RestoreLadoKnowledgeArchiveRequest",
	"ControllersUpdateLadoKnowledgeGardenRequest":       "UpdateLadoKnowledgeGardenRequest",
	"ControllersLadoKnowledgeGardenSettingsResponse":    "LadoKnowledgeGardenSettingsResponse",
	"ControllersLadoKnowledgeArchivedResponse":          "LadoKnowledgeArchivedResponse",
	"ControllersLadoKnowledgeMergeResponse":             "LadoKnowledgeMergeResponse",
	"ControllersLadoKnowledgeGardenCountsResponse":      "LadoKnowledgeGardenCountsResponse",
	"ControllersLadoKnowledgeGardenRunResponse":         "LadoKnowledgeGardenRunResponse",
	"ControllersLadoKnowledgeGardenReportNoteResponse":  "LadoKnowledgeGardenReportNoteResponse",
	"ControllersLadoKnowledgeGardenReportResponse":      "LadoKnowledgeGardenReportResponse",
	"ControllersLadoKnowledgeGardenResponse":            "LadoKnowledgeGardenResponse",
}

// ladoKnowledgeGardenOperations are the routes of archiving, merging,
// confirming and the knowledge gardener. The session routes take the
// project from the session, as the write route does; the project routes are
// the owner's in the app.
func ladoKnowledgeGardenOperations() []operation {
	slug := []any{controllers.LadoKnowledgeSlugParam{}}
	projectID := []any{controllers.LadoProjectIDParam{}}
	return []operation{
		{
			method: http.MethodPost, path: "/api/v1/lado/knowledge/notes/{slug}/archive", id: "archiveLadoKnowledgeNote", tag: "lado",
			summary:    "Archive a knowledge note for a running session of a LADO mode project: the note leaves notes/, the index and the note count and its content stays in the folder's archive with the reason and the note that replaces it; baseRevision is the revision the session read",
			pathParams: slug,
			reqBody:    controllers.ArchiveLadoKnowledgeNoteRequest{},
			resps:      ladoResps(http.StatusOK, controllers.LadoKnowledgeArchivedResponse{}, http.StatusBadRequest, http.StatusNotFound, http.StatusConflict),
		},
		{
			method: http.MethodPost, path: "/api/v1/lado/knowledge/notes/{slug}/restore", id: "restoreLadoKnowledgeNote", tag: "lado",
			summary:    "Bring an archived knowledge note back for a running session as the revision after the archived one; baseRevision is the revision it was archived at, and a slug notes/ holds is refused",
			pathParams: slug,
			reqBody:    controllers.LadoKnowledgeRevisionRequest{},
			resps:      ladoResps(http.StatusOK, controllers.LadoKnowledgeNoteResponse{}, http.StatusBadRequest, http.StatusNotFound, http.StatusConflict),
		},
		{
			method: http.MethodPost, path: "/api/v1/lado/knowledge/notes/{slug}/confirm", id: "confirmLadoKnowledgeNote", tag: "lado",
			summary:    "Confirm a knowledge note for a running session: its next revision records each source's blob at the base branch, so the note is fresh again; a source the base branch lacks is refused, and a project LADO cannot compare is LADO_KNOWLEDGE_UNCHECKABLE",
			pathParams: slug,
			reqBody:    controllers.LadoKnowledgeRevisionRequest{},
			resps:      ladoResps(http.StatusOK, controllers.LadoKnowledgeNoteResponse{}, http.StatusBadRequest, http.StatusNotFound, http.StatusConflict),
		},
		{
			method: http.MethodPost, path: "/api/v1/lado/knowledge/merges", id: "mergeLadoKnowledgeNotes", tag: "lado",
			summary: "Merge knowledge notes for a running session in one step: write the into note and archive every from note, superseded by it; one from note at another revision leaves every file as it was",
			reqBody: controllers.MergeLadoKnowledgeNotesRequest{},
			resps:   ladoResps(http.StatusOK, controllers.LadoKnowledgeMergeResponse{}, http.StatusBadRequest, http.StatusNotFound, http.StatusConflict),
		},
		{
			method: http.MethodPost, path: "/api/v1/lado/knowledge/garden/report", id: "submitLadoKnowledgeGardenReport", tag: "lado",
			summary: "End a knowledge gardener session's run with its report; the counts are the changes LADO recorded and each note's reason comes from the report",
			reqBody: controllers.SubmitLadoKnowledgeGardenReportRequest{},
			resps:   ladoResps(http.StatusOK, controllers.LadoKnowledgeGardenRunResponse{}, http.StatusBadRequest, http.StatusNotFound, http.StatusConflict),
		},
		{
			method: http.MethodPut, path: "/api/v1/lado/projects/{projectId}/knowledge/garden", id: "updateLadoKnowledgeGarden", tag: "lado",
			summary:    "Replace a project's knowledge gardener settings: on or off, the note ratio, stale count and index overflow that start a run, the changes one run may make and the hours between runs",
			pathParams: projectID,
			reqBody:    controllers.UpdateLadoKnowledgeGardenRequest{},
			resps:      ladoResps(http.StatusOK, controllers.LadoKnowledgeGardenSettingsResponse{}, http.StatusBadRequest, http.StatusNotFound, http.StatusConflict),
		},
		{
			method: http.MethodPost, path: "/api/v1/lado/projects/{projectId}/knowledge/garden/runs", id: "requestLadoKnowledgeGardenRun", tag: "lado",
			summary:    "Request a knowledge gardener run of a project now; an active run is returned as it is, and with nothing to tidy the run ends at once as nothing_to_do without a session",
			pathParams: projectID,
			resps:      ladoResps(http.StatusOK, controllers.LadoKnowledgeGardenRunResponse{}, http.StatusBadRequest, http.StatusNotFound, http.StatusConflict),
		},
		{
			method: http.MethodPost, path: "/api/v1/lado/projects/{projectId}/knowledge/archive/{slug}/restore", id: "restoreLadoKnowledgeArchive", tag: "lado",
			summary:    "Bring an archived knowledge note back for the owner as the revision after the archived one; a slug notes/ holds is refused",
			pathParams: []any{controllers.LadoProjectIDParam{}, controllers.LadoKnowledgeSlugParam{}},
			reqBody:    controllers.RestoreLadoKnowledgeArchiveRequest{},
			resps:      ladoResps(http.StatusOK, controllers.LadoKnowledgeNoteResponse{}, http.StatusBadRequest, http.StatusNotFound, http.StatusConflict),
		},
	}
}
