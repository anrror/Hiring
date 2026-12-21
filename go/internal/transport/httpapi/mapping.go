package httpapi

import (
	agentapp "github.com/anrror/Hiring/go/internal/agent/application"
	agentdomain "github.com/anrror/Hiring/go/internal/agent/domain"
	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	evidencedomain "github.com/anrror/Hiring/go/internal/evidence/domain"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
	recruitingdomain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

// The transport decodes JSON into anonymous structs and maps them here to
// application request types so that wire and use-case shapes can evolve
// independently.

type jobReq struct {
	Title, Dept, Location, JD, RubricID string
	Headcount                           int
	Requirements                        []string
}

func recruitingJobReq(r struct {
	Title        string   `json:"title"`
	Dept         string   `json:"dept"`
	Location     string   `json:"location"`
	Headcount    int      `json:"headcount"`
	JD           string   `json:"jd"`
	Requirements []string `json:"requirements"`
	RubricID     string   `json:"rubric_id"`
}) (out recruitingapp.CreateJobRequest) {
	out.Title = r.Title
	out.Dept = r.Dept
	out.Location = r.Location
	out.Headcount = r.Headcount
	out.JD = r.JD
	out.Requirements = r.Requirements
	out.RubricID = r.RubricID
	return out
}

func recruitingAppReq(r struct {
	JobID          string `json:"job_id"`
	CandidateName  string `json:"candidate_name"`
	CandidateEmail string `json:"candidate_email"`
	CandidatePhone string `json:"candidate_phone"`
	Source         string `json:"source"`
	ResumeText     string `json:"resume_text"`
}) recruitingapp.CreateApplicationRequest {
	return recruitingapp.CreateApplicationRequest{
		JobID: r.JobID, CandidateName: r.CandidateName, CandidateEmail: r.CandidateEmail,
		CandidatePhone: r.CandidatePhone, Source: r.Source, ResumeText: r.ResumeText,
	}
}

func recruitingOfferReq(r struct {
	ApplicationID string `json:"application_id"`
	BaseSalaryFen int64  `json:"base_salary_fen"`
	BonusMonths   int    `json:"bonus_months"`
	Equity        string `json:"equity"`
	StartDate     string `json:"start_date"`
}) recruitingapp.CreateOfferRequest {
	return recruitingapp.CreateOfferRequest{
		ApplicationID: r.ApplicationID, BaseSalaryFen: r.BaseSalaryFen,
		BonusMonths: r.BonusMonths, Equity: r.Equity, StartDate: r.StartDate,
	}
}

func interviewSessionReq(r struct {
	JobID         string `json:"job_id"`
	Title         string `json:"title"`
	CandidateID   string `json:"candidate_id"`
	InterviewerID string `json:"interviewer_id"`
	RubricID      string `json:"rubric_id"`
}) interviewapp.CreateSessionRequest {
	return interviewapp.CreateSessionRequest{JobID: r.JobID, Title: r.Title, CandidateID: r.CandidateID, InterviewerID: r.InterviewerID, RubricID: r.RubricID}
}

func evidenceDraftReq(r struct {
	SessionID     string   `json:"session_id"`
	RubricID      string   `json:"rubric_id"`
	RubricVersion int      `json:"rubric_version"`
	CompetencyIDs []string `json:"competency_ids"`
}) evidenceapp.CreateDraftRequest {
	return evidenceapp.CreateDraftRequest{SessionID: r.SessionID, RubricID: r.RubricID, RubricVersion: r.RubricVersion, CompetencyIDs: r.CompetencyIDs}
}

type evidenceItemPayload struct {
	CompetencyID string  `json:"competency_id"`
	Text         string  `json:"text"`
	StartMs      int     `json:"start_ms"`
	EndMs        int     `json:"end_ms"`
	Speaker      string  `json:"speaker"`
	Confidence   float64 `json:"confidence"`
	Source       string  `json:"source"`
}

func evidenceItems(in []evidenceItemPayload) []evidencedomain.EvidenceItem {
	out := make([]evidencedomain.EvidenceItem, 0, len(in))
	for _, it := range in {
		out = append(out, evidencedomain.EvidenceItem{
			CompetencyID: it.CompetencyID,
			Quote:        evidencedomain.EvidenceQuote{Text: it.Text, StartMs: it.StartMs, EndMs: it.EndMs, Speaker: it.Speaker},
			Confidence:   it.Confidence,
			Source:       it.Source,
		})
	}
	return out
}

func domainStage(s string) recruitingdomain.Stage {
	return recruitingdomain.Stage(s)
}

func agentKind(s string) agentdomain.AgentKind {
	return agentdomain.AgentKind(s)
}

var (
	_ = agentapp.RunView{}
	_ = jobReq{}
	_ = evidenceapp.EvaluationView{}
	_ = recruitingdomain.StageNew
)
