package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats/alias"
	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/ats/parser"
	"github.com/teranos/QNTX/ats/so/actions/prompt"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/ai/provider"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

const (
	// Default query limit when parsing ax queries without explicit limit
	defaultAxQueryLimit = 100
)

// PromptExecuteRequest represents a request to execute a prompt
type PromptExecuteRequest struct {
	AxQuery      string `json:"ax_query"`
	Template     string `json:"template"`
	SystemPrompt string `json:"system_prompt,omitempty"`
	Provider     string `json:"provider,omitempty"` // "openrouter" or "local"
	Model        string `json:"model,omitempty"`
}

// PromptDirectRequest represents a request to execute a prompt without attestations
type PromptDirectRequest struct {
	Template            string    `json:"template"` // Prompt template with optional {{field}} placeholders
	SystemPrompt        string    `json:"system_prompt,omitempty"`
	Provider            string    `json:"provider,omitempty"` // "openrouter" or "local"
	Model               string    `json:"model,omitempty"`
	ElementID           string    `json:"element_id,omitempty"`           // Element that initiated execution; used as actor for the result attestation
	ParentElementID     string    `json:"parent_element_id,omitempty"`    // Parent element ID for conversation history assembly (stream elements send their parent)
	UpstreamAttestation *types.As `json:"upstream_attestation,omitempty"` // Triggering attestation — enables {{field}} interpolation
	FileIDs             []string  `json:"file_ids,omitempty"`             // Attached document/image file IDs for multimodal prompts
	// Socket is the caller's websocket, as the node named it in its first
	// message there: the stream is sent to it and no other. A request naming
	// none, or a socket that is not the caller's, is answered whole in the
	// response and streamed to nobody.
	Socket string `json:"socket,omitempty"`
}

// PromptDirectResponse represents the direct execution response
type PromptDirectResponse struct {
	Response         string                `json:"response"`
	Model            string                `json:"model,omitempty"`
	AttestationID    string                `json:"attestation_id,omitempty"`
	Attestation      *protocol.Attestation `json:"attestation,omitempty"` // Full attestation with signature
	PromptTokens     int                   `json:"prompt_tokens,omitempty"`
	CompletionTokens int                   `json:"completion_tokens,omitempty"`
	TotalTokens      int                   `json:"total_tokens,omitempty"`
	Error            string                `json:"error,omitempty"`
	// Served is how the call was served, when its provider reports it:
	// requested provider and model beside the upstream that served it.
	Served *provider.Served `json:"served,omitempty"`
	// Streamed is whether the answer was also streamed to the socket the
	// request named. False is said: a page that named its socket and was
	// answered whole draws the answer from here, since no stream comes.
	Streamed bool `json:"streamed"`
}

// Result represents the output of a prompt execution
type Result struct {
	// SourceAttestationID is the ID of the attestation that was processed
	SourceAttestationID string `json:"source_attestation_id"`

	// Prompt is the interpolated prompt that was sent to the LLM
	Prompt string `json:"prompt"`

	// Response is the LLM's response
	Response string `json:"response"`

	// ResultAttestationID is the ID of the created result attestation
	ResultAttestationID string `json:"result_attestation_id,omitempty"`

	// Token usage tracking
	PromptTokens     int `json:"prompt_tokens,omitempty"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
	TotalTokens      int `json:"total_tokens,omitempty"`
}

// PromptExecuteResponse represents the execution response
type PromptExecuteResponse struct {
	Results          []Result `json:"results"`
	AttestationCount int      `json:"attestation_count"`
	Error            string   `json:"error,omitempty"`
}

// forwardToProviderPlugin re-encodes the request and forwards it to the named plugin's
// prompt handler. Returns true if forwarded, false if the provider is local or unknown.
func (s *QNTXServer) forwardToProviderPlugin(w http.ResponseWriter, r *http.Request, providerName string, body any, endpoint string) bool {
	if s.servicesManager.LLMProvides(providerName) {
		return false
	}
	if !s.pluginRegistry.IsReady(providerName) {
		return false
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		writeWrappedError(w, s.logger, errors.Wrap(err, "failed to re-encode request for plugin"), governance.Say("plugin-forward-failed"), http.StatusInternalServerError)
		return true
	}
	r.Body = io.NopCloser(bytes.NewReader(encoded))
	r.ContentLength = int64(len(encoded))
	r.URL.Path = "/api/" + providerName + endpoint

	s.handlePluginRequest(w, r)
	return true
}

// HandlePromptExecute handles POST /api/prompt/execute
// Executes a prompt template against attestations and returns LLM responses
func (s *QNTXServer) HandlePromptExecute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, governance.Say("method-not-allowed-2"))
		return
	}

	s.logger.Infow("Prompt execute request")

	var req PromptExecuteRequest
	if err := readJSON(w, r, &req); err != nil {
		return
	}

	providerName, err := prompt.ProviderNamed(req.Provider)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.forwardToProviderPlugin(w, r, providerName, req, "/prompt/execute") {
		return
	}

	// Validation
	if strings.TrimSpace(req.AxQuery) == "" {
		writeError(w, http.StatusBadRequest, governance.Say("ax-query-is-required"))
		return
	}
	if strings.TrimSpace(req.Template) == "" {
		writeError(w, http.StatusBadRequest, governance.Say("template-is-required"))
		return
	}

	// Validate template syntax
	if err := prompt.ValidateTemplate(req.Template); err != nil {
		writeWrappedError(w, s.logger, errors.Wrap(err, "template validation failed"),
			governance.Say("invalid-template"), http.StatusBadRequest)
		return
	}

	// Parse the ax query
	args := strings.Fields(req.AxQuery)
	filter, err := parser.ParseAxCommandWithContext(args, 0, parser.ErrorContextPlain)
	if err != nil {
		// A wrapped warning went unrecognised and the query was refused with a
		// 400, when parsing had in fact succeeded with something to say.
		var warning *parser.ParseWarning
		if !errors.As(err, &warning) {
			writeWrappedError(w, s.logger, errors.Wrap(err, "failed to parse ax query"),
				governance.Say("invalid-ax-query"), http.StatusBadRequest)
			return
		}
	}

	// Create query store and alias resolver
	queryStore := s.held.ServedUniverse().Queries()
	aliasStore := s.held.ServedUniverse().Aliases()
	aliasResolver := alias.NewResolver(aliasStore)

	// Create AI client based on request or config
	client, err := s.createPromptAIClient(providerName, req.Model)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("no-llm-router"), http.StatusServiceUnavailable)
		return
	}

	// Execute the prompt using one-shot mode
	promptResults, err := prompt.ExecuteOneShot(
		r.Context(),
		queryStore,
		aliasResolver,
		client,
		*filter,
		req.Template,
		req.SystemPrompt,
	)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("prompt-execution-failed"), http.StatusInternalServerError)
		return
	}

	// Convert prompt.Result to server.Result
	results := make([]Result, len(promptResults))
	for i, pr := range promptResults {
		results[i] = Result{
			SourceAttestationID: pr.SourceAttestationID,
			Prompt:              pr.Prompt,
			Response:            pr.Response,
			ResultAttestationID: pr.ResultAttestationID,
			PromptTokens:        pr.Usage.PromptTokens,
			CompletionTokens:    pr.Usage.CompletionTokens,
			TotalTokens:         pr.Usage.TotalTokens,
		}
	}

	resp := PromptExecuteResponse{
		Results:          results,
		AttestationCount: len(results),
	}

	respond(w, s.logger, http.StatusOK, resp)
}

// createPromptAIClient creates an AI client for prompt execution
func (s *QNTXServer) createPromptAIClient(providerName, model string) (provider.AIClient, error) {
	return s.createAIClient(providerName, model, "prompt-execute")
}

// HandlePromptDirect handles POST /api/prompt/direct
// Executes a prompt template directly without attestation interpolation
func (s *QNTXServer) HandlePromptDirect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, governance.Say("method-not-allowed-2"))
		return
	}

	var req PromptDirectRequest
	if err := readJSON(w, r, &req); err != nil {
		return
	}

	if req.Template == "" {
		writeError(w, http.StatusBadRequest, governance.Say("template-is-required"))
		return
	}

	// If provider matches a running plugin, forward the entire request to it.
	// The plugin handles frontmatter, attachments, attestations, and the LLM call.
	providerName, err := prompt.ProviderNamed(req.Provider)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.forwardToProviderPlugin(w, r, providerName, req, "/prompt/direct") {
		return
	}

	// Parse frontmatter to extract config
	doc, err := prompt.ParseFrontmatter(req.Template)
	if err != nil {
		wrappedErr := errors.Wrap(err, "failed to parse frontmatter")
		writeWrappedError(w, s.logger, wrappedErr, governance.Say("failed-to-parse-frontmatter"), http.StatusBadRequest)
		return
	}

	// Resolve prompt text from template body + optional upstream attestation
	promptText, err := resolvePromptText(doc, req.UpstreamAttestation)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("template-interpolation-failed"), http.StatusBadRequest)
		return
	}

	// Determine model (request > frontmatter > config default)
	modelName := req.Model
	if modelName == "" && doc.Metadata.Model != "" {
		modelName = doc.Metadata.Model
	}

	client, err := s.createAIClient(providerName, modelName, "prompt-direct")
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("no-llm-router"), http.StatusServiceUnavailable)
		return
	}

	chatReq := s.buildDirectChatRequest(r.Context(), req, promptText, modelName, doc)

	caller, gated := auth.AdmissionFrom(r.Context())
	resp, streamed, err := s.answerDirect(r.Context(), client, chatReq, req, caller, gated)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("prompt-execution-failed"), http.StatusInternalServerError)
		return
	}

	// TODO(ATS): After stream completes, create attestation with signal summary
	// (mean confidence, mean entropy, token count, low-confidence spans).
	// See inference-internals.md checklist item ATS.

	// TODO: attestation subject should reflect the actual model that ran, not the
	// requested model from frontmatter. When frontmatter says "anthropic/claude-haiku-4.5"
	// but the request routes through llama.cpp, the attestation subject is wrong.
	// Fix: prefer resp.Model (actual) over req/frontmatter model (requested).
	if modelName == "" && resp.Model != "" {
		modelName = resp.Model
	}

	attestationID, createdAttestation := s.storePromptResultAttestation(resp, req, modelName)

	response := PromptDirectResponse{
		Response:         resp.Content,
		AttestationID:    attestationID,
		Attestation:      createdAttestation,
		PromptTokens:     resp.Usage.PromptTokens,
		CompletionTokens: resp.Usage.CompletionTokens,
		TotalTokens:      resp.Usage.TotalTokens,
		Served:           resp.Served,
		Streamed:         streamed,
	}

	respond(w, s.logger, http.StatusOK, response)
}

// answerDirect answers a direct prompt, streaming it to the socket the request
// names when that socket is the caller's and an element is named for the
// stream, and whole otherwise. streamed says which.
func (s *QNTXServer) answerDirect(ctx context.Context, client provider.AIClient, chatReq provider.ChatRequest, req PromptDirectRequest, caller auth.Admission, gated bool) (resp *provider.ChatResponse, streamed bool, err error) {
	// "3. who? the receiver?": a stream is sent to the socket that asked for it.
	receiver, received := s.receiverOf(req.Socket, caller, gated)
	if req.Socket != "" && !received {
		s.logger.Warnw("A prompt named a socket that is not the caller's, and is answered whole and streamed to nobody",
			"socket", req.Socket, "identity", caller.Identity, "element_id", req.ElementID)
	}
	if streamClient, ok := client.(provider.StreamingAIClient); ok && req.ElementID != "" && received {
		return s.executeStreamingPrompt(ctx, streamClient, chatReq, req.ElementID, req.Provider, receiver), true, nil
	}
	resp, err = client.Chat(ctx, chatReq)
	if err != nil {
		s.logger.Errorw("Prompt direct execution failed", "error", err, "provider", req.Provider)
		return nil, false, errors.Wrap(err, "the prompt was not answered")
	}
	return resp, false, nil
}

// resolvePromptText interpolates the template body with an upstream attestation if provided,
// otherwise returns the body as-is.
func resolvePromptText(doc *prompt.PromptDocument, upstream *types.As) (string, error) {
	if upstream == nil {
		return doc.Body, nil
	}
	// A body with no placeholders parses fine, so an error here is a body that
	// has them and got one wrong. Using it as-is sends {{sbject}} to the model
	// verbatim and charges for the answer.
	tmpl, err := prompt.Parse(doc.Body)
	if err != nil {
		return "", errors.Wrapf(err, "the prompt template does not parse")
	}
	interpolated, err := tmpl.Execute(upstream)
	if err != nil {
		return "", errors.Wrapf(err, "failed to interpolate template with upstream attestation %s", upstream.ID)
	}
	return interpolated, nil
}

// buildDirectChatRequest assembles a ChatRequest from the parsed template, conversation
// history, frontmatter metadata, and file attachments.
func (s *QNTXServer) buildDirectChatRequest(ctx context.Context, req PromptDirectRequest, promptText, modelName string, doc *prompt.PromptDocument) provider.ChatRequest {
	conversationMessages := s.assembleConversationHistory(ctx, req)

	chatReq := provider.ChatRequest{
		SystemPrompt: req.SystemPrompt,
		UserPrompt:   promptText,
	}

	// When we have conversation history, use Messages for multi-turn instead of single-turn fields
	if len(conversationMessages) > 0 {
		if req.SystemPrompt != "" {
			chatReq.Messages = append(chatReq.Messages, provider.NewTextMessage("system", req.SystemPrompt))
		}
		chatReq.Messages = append(chatReq.Messages, conversationMessages...)
		chatReq.Messages = append(chatReq.Messages, provider.NewTextMessage("user", promptText))
	}

	if modelName != "" {
		chatReq.Model = &modelName
	}
	if doc.Metadata.Temperature != nil {
		chatReq.Temperature = doc.Metadata.Temperature
	}
	if doc.Metadata.MaxTokens != nil {
		chatReq.MaxTokens = doc.Metadata.MaxTokens
	}

	s.attachFiles(&chatReq, req.FileIDs)

	return chatReq
}

// assembleConversationHistory builds multi-turn message history from the canvas meld graph.
// This is what makes follow-up prompts remember previous turns — the canvas IS the conversation.
func (s *QNTXServer) assembleConversationHistory(ctx context.Context, req PromptDirectRequest) []provider.Message {
	if req.ElementID == "" || s.conversationAssembler == nil {
		return nil
	}

	// Use parent element ID for history assembly when available.
	// Stream elements send their own ID as element_id (for WebSocket subscription matching)
	// but the parent is the one already persisted in a composition.
	historyElementID := req.ElementID
	if req.ParentElementID != "" {
		historyElementID = req.ParentElementID
	}

	s.logger.Infow("Assembling conversation history",
		"element_id", req.ElementID, "history_element_id", historyElementID)

	history, err := s.conversationAssembler.AssembleMessages(ctx, historyElementID)
	if err != nil {
		s.logger.Warnw("Failed to assemble conversation history, proceeding without",
			"element_id", historyElementID, "error", err)
		return nil
	}

	if len(history) > 0 {
		s.logger.Infow("Assembled conversation history",
			"element_id", historyElementID, "message_count", len(history))
	} else {
		s.logger.Infow("No conversation history found", "element_id", historyElementID)
	}

	return history
}

// attachFiles reads file IDs and appends multimodal content parts (images, PDFs) to the chat request.
func (s *QNTXServer) attachFiles(chatReq *provider.ChatRequest, fileIDs []string) {
	for _, fid := range fileIDs {
		mime, b64, err := s.readFileBase64(fid)
		if err != nil {
			s.logger.Warnw("Skipping attached file",
				"file_id", fid, "error", errors.Wrapf(err, "failed to read attachment %s", fid))
			continue
		}

		switch {
		case strings.HasPrefix(mime, "image/"):
			chatReq.Attachments = append(chatReq.Attachments, provider.ContentPart{
				Type: "image_url",
				ImageURL: &provider.ContentPartImage{
					URL: "data:" + mime + ";base64," + b64,
				},
			})
		case mime == "application/pdf":
			chatReq.Attachments = append(chatReq.Attachments, provider.ContentPart{
				Type: "file",
				File: &provider.ContentPartFile{
					Filename: fid,
					FileData: "data:" + mime + ";base64," + b64,
				},
			})
		default:
			s.logger.Warnw("Unsupported MIME type for LLM attachment, skipping",
				"file_id", fid, "mime", mime)
			continue
		}

		s.logger.Debugw("Attached file to prompt",
			"file_id", fid, "mime", mime, "size_kb", len(b64)*3/4/1024)
	}
}

// storePromptResultAttestation creates a prompt-result attestation so the response
// is discoverable in the graph. Only creates when an element context exists.
func (s *QNTXServer) storePromptResultAttestation(resp *provider.ChatResponse, req PromptDirectRequest, modelName string) (string, *protocol.Attestation) {
	if req.ElementID == "" {
		return "", nil
	}

	actor := "element:" + req.ElementID
	subject := modelName
	if subject == "" {
		subject = "unknown-model"
	}

	asid, err := identity.GenerateASUID("AS", subject, "prompt-result", req.ElementID)
	if err != nil {
		s.logger.Warnw("Failed to generate ASID for prompt-result attestation",
			"element_id", req.ElementID, "error", err)
		return "", nil
	}

	now := time.Now()
	as := &types.As{
		ID:         asid,
		Subjects:   []string{subject},
		Predicates: []string{"prompt-result"},
		Contexts:   []string{req.ElementID},
		Actors:     []string{actor},
		Timestamp:  now,
		Source:     "prompt-direct",
		Attributes: map[string]any{
			"response": resp.Content,
			"template": req.Template,
		},
		CreatedAt: now,
	}
	// What the provider reports of how the call was served, each under its
	// own name: the subject stays the model asked for, and what answered is
	// written beside it, never over it.
	for key, value := range servedAttributes(resp.Served) {
		as.Attributes[key] = value
	}

	if err := s.held.Served().CreateAttestation(as); err != nil {
		s.logger.Warnw("Failed to create prompt-result attestation",
			"element_id", req.ElementID, "asid", asid, "error", err)
		return "", nil
	}

	s.logger.Infow("Created prompt-result attestation",
		"asid", asid, "subject", subject, "element_id", req.ElementID)

	createdAttestation, err := protocol.AttestationFromTypes(as)
	if err != nil {
		s.logger.Warnw("Failed to convert attestation to protocol format",
			"asid", asid, "error", err)
		return asid, nil
	}

	return asid, createdAttestation
}

// receiverOf is the socket a stream is sent to: the one named, when the node
// holds it, it was admitted as the caller was, and it stands in the namespace
// the caller asked in (nothing crosses, ADR-026). None is no receiver, and
// nothing is sent to everyone instead.
func (s *QNTXServer) receiverOf(socket string, caller auth.Admission, gated bool) (audience, bool) {
	if socket == "" {
		return audience{}, false
	}
	asked, err := s.universeFor(caller, gated)
	if err != nil {
		return audience{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for client := range s.clients {
		if client.id == socket && client.admitted.Identity == caller.Identity && client.in == asked.Name() {
			return toClient(socket), true
		}
	}
	return audience{}, false
}

// executeStreamingPrompt runs the LLM call in streaming mode, sending chunks
// over WebSocket to the receiver as they arrive. Returns the assembled full response.
func (s *QNTXServer) executeStreamingPrompt(ctx context.Context, streamClient provider.StreamingAIClient, chatReq provider.ChatRequest, elementID, providerName string, to audience) *provider.ChatResponse {
	streamChan := make(chan provider.StreamChunk, 32)

	go func() {
		if streamErr := streamClient.ChatStreaming(ctx, chatReq, streamChan); streamErr != nil {
			s.logger.Errorw("Streaming prompt failed, channel will close",
				"error", streamErr, "provider", providerName)
		}
	}()

	var content strings.Builder
	var streamModel string
	var promptTokens, completionTokens, totalTokens int
	var served *provider.Served

	for chunk := range streamChan {
		if chunk.Error != nil {
			s.logger.Errorw("Stream chunk error", "error", chunk.Error)
			continue
		}

		content.WriteString(chunk.Content)

		msg := LLMStreamMessage{
			Type:    "llm_stream",
			JobID:   elementID,
			Content: chunk.Content,
			Done:    chunk.Done,
			Model:   chunk.Model,
		}

		if chunk.Done {
			msg.PromptTokens = chunk.PromptTokens
			msg.CompletionTokens = chunk.CompletionTokens
			msg.TotalTokens = chunk.TotalTokens
		}
		if chunk.Served != nil {
			msg.Served = chunk.Served
			served = chunk.Served
		}

		if chunk.Signal != nil {
			msg.Signal = &LLMTokenSignal{
				Confidence: chunk.Signal.Confidence,
				Entropy:    chunk.Signal.Entropy,
				TopGap:     chunk.Signal.TopGap,
			}
			for _, tc := range chunk.Signal.TopK {
				msg.Signal.TopK = append(msg.Signal.TopK, LLMTokenCandidate{
					ID:   tc.ID,
					Text: tc.Text,
					Prob: tc.Prob,
				})
			}
			for _, stage := range chunk.Signal.SamplerStages {
				ss := SamplerStageSignal{
					Name:        stage.Name,
					ActiveCount: stage.ActiveCount,
					Top1Prob:    stage.Top1Prob,
					Entropy:     stage.Entropy,
				}
				for _, tc := range stage.TopK {
					ss.TopK = append(ss.TopK, LLMTokenCandidate{
						ID:   tc.ID,
						Text: tc.Text,
						Prob: tc.Prob,
					})
				}
				msg.Signal.SamplerStages = append(msg.Signal.SamplerStages, ss)
			}
		}

		s.sendLLMStream(to, msg)

		if chunk.Done {
			streamModel = chunk.Model
			promptTokens = chunk.PromptTokens
			completionTokens = chunk.CompletionTokens
			totalTokens = chunk.TotalTokens
		}
	}

	return &provider.ChatResponse{
		Content: content.String(),
		Model:   streamModel,
		Usage: provider.Usage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      totalTokens,
		},
		Served: served,
	}
}

// servedAttributes are a provider's report of how a call was served, as
// attestation attributes; a field it did not report is left out.
func servedAttributes(served *provider.Served) map[string]any {
	attrs := map[string]any{}
	if served == nil {
		return attrs
	}
	for key, value := range map[string]string{
		"requested_provider": served.RequestedProvider,
		"requested_model":    served.RequestedModel,
		"upstream_provider":  served.UpstreamProvider,
		"executed_model":     served.ExecutedModel,
		"response_model":     served.ResponseModel,
		"request_id":         served.RequestID,
		"pricing_source":     served.PricingSource,
	} {
		if value != "" {
			attrs[key] = value
		}
	}
	if served.CostUSD != nil {
		attrs["cost_usd"] = *served.CostUSD
	}
	// A count reported says whether it fell back too; a fallback is reported
	// with no count as well.
	if served.AttemptCount > 0 {
		attrs["attempt_count"] = served.AttemptCount
	}
	if served.AttemptCount > 0 || served.Fallback {
		attrs["fallback"] = served.Fallback
	}
	return attrs
}

// PromptSaveRequest represents a request to save a prompt
type PromptSaveRequest struct {
	Name         string `json:"name"`
	Template     string `json:"template"`
	SystemPrompt string `json:"system_prompt,omitempty"`
	AxPattern    string `json:"ax_pattern,omitempty"`
	Provider     string `json:"provider,omitempty"`
	Model        string `json:"model,omitempty"`
}

// HandlePromptList handles GET /api/prompt/list
// Returns all stored prompts
func (s *QNTXServer) HandlePromptList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, governance.Say("method-not-allowed-2"))
		return
	}

	s.logger.Infow("Prompt list request")

	store := s.held.ServedUniverse().Prompts()
	prompts, err := store.ListPrompts(r.Context(), 100)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-list-prompts"), http.StatusInternalServerError)
		return
	}

	respond(w, s.logger, http.StatusOK, map[string]any{
		"prompts": prompts,
		"count":   len(prompts),
	})
}

// HandlePromptGet handles GET /api/prompt/{id}
// Returns a specific prompt by ID
func (s *QNTXServer) HandlePromptGet(w http.ResponseWriter, r *http.Request, promptID string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, governance.Say("method-not-allowed-2"))
		return
	}

	store := s.held.ServedUniverse().Prompts()
	p, err := store.GetPromptByID(r.Context(), promptID)
	if errors.Is(err, prompt.ErrNotFound) {
		writeError(w, http.StatusNotFound, governance.Say("prompt-not-found"))
		return
	}
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-get-prompt"), http.StatusInternalServerError)
		return
	}

	respond(w, s.logger, http.StatusOK, p)
}

// HandlePromptVersions handles GET /api/prompt/{name}/versions
// Returns version history for a prompt
func (s *QNTXServer) HandlePromptVersions(w http.ResponseWriter, r *http.Request, promptName string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, governance.Say("method-not-allowed-2"))
		return
	}

	store := s.held.ServedUniverse().Prompts()
	versions, err := store.GetPromptVersions(r.Context(), promptName, 16)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-get-prompt-versions"), http.StatusInternalServerError)
		return
	}

	respond(w, s.logger, http.StatusOK, map[string]any{
		"versions": versions,
		"count":    len(versions),
	})
}

// HandlePromptSave handles POST /api/prompt/save
// Saves a new prompt or creates a new version
func (s *QNTXServer) HandlePromptSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, governance.Say("method-not-allowed-2"))
		return
	}

	s.logger.Infow("Prompt save request")

	var req PromptSaveRequest
	if err := readJSON(w, r, &req); err != nil {
		return
	}

	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, governance.Say("name-is-required"))
		return
	}
	if strings.TrimSpace(req.Template) == "" {
		writeError(w, http.StatusBadRequest, governance.Say("template-is-required"))
		return
	}

	store := s.held.ServedUniverse().Prompts()
	storedPrompt := &prompt.StoredPrompt{
		Name:         req.Name,
		Template:     req.Template,
		SystemPrompt: req.SystemPrompt,
		AxPattern:    req.AxPattern,
		Provider:     req.Provider,
		Model:        req.Model,
	}

	// Default actor - could be from auth later
	actor := "user"

	saved, err := store.SavePrompt(r.Context(), storedPrompt, actor)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-save-prompt"), http.StatusInternalServerError)
		return
	}

	respond(w, s.logger, http.StatusCreated, saved)
}

// createAIClient creates a gRPC-backed AI client for the named provider, or
// says why the node has no LLM router to reach it through.
func (s *QNTXServer) createAIClient(providerName, model, operationType string) (provider.AIClient, error) {
	router, err := s.servicesManager.GetLLMRouter()
	if err != nil {
		return nil, errors.Wrapf(err, "no LLM router to reach provider %s for %s", providerName, operationType)
	}
	return provider.NewGRPCLLMClient(router, providerName), nil
}

// HandlePrompt routes prompt-related requests
func (s *QNTXServer) HandlePrompt(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/prompt")

	switch {
	case path == "/execute":
		s.HandlePromptExecute(w, r)
	case path == "/direct":
		s.HandlePromptDirect(w, r)
	case path == "/list":
		s.HandlePromptList(w, r)
	case path == "/save":
		s.HandlePromptSave(w, r)
	case strings.HasSuffix(path, "/versions"):
		// /api/prompt/{name}/versions
		name := strings.TrimSuffix(strings.TrimPrefix(path, "/"), "/versions")
		s.HandlePromptVersions(w, r, name)
	case strings.HasPrefix(path, "/"):
		// /api/prompt/{id}
		promptID := strings.TrimPrefix(path, "/")
		if promptID != "" {
			s.HandlePromptGet(w, r, promptID)
			return
		}
		fallthrough
	default:
		writeError(w, http.StatusNotFound, governance.Say("unknown-prompt-endpoint"))
	}
}
