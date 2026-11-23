## Evidence (facts gathered 23 Nov 2026; data only)

E1. The Gemini API docs make the Interactions API the default and call generateContent "legacy". Interactions chains turns with previous_interaction_id, supports stateless (store=false, resend full history) and stateful (store=true, server holds context), and "the SDKs automatically handle thought signatures" when you append the full response object to history. (research/gemini-mechanics-and-google-conventions.md; aistudio.google.com/docs/llms.txt; thought-signatures page)

E2. On generateContent, thought signatures are handled by YOU: the first functionCall part of each step must carry its signature or the request is a 400; parallel calls must be returned all-calls-then-all-results. The official SDKs still handle this if you append the full response object, but the rules are the caller's to respect. (research/gemini-mechanics; thought-signatures generateContent page)

E3. THE SUBSCRIPTION PATH (present-as-agy, the owner's default daily auth) speaks ONLY the Cloud Code Assist endpoint: POST https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse, with v1internal:loadCodeAssist (returns the cloudaicompanionProject + tier) and v1internal:fetchAvailableModels for bootstrap. This is the generateContent family wrapped in an Antigravity envelope {project, modelInfo, labels, sessionId/cascadeId/trajectoryId, epochMs}. It does NOT expose the Interactions API. (research/perch-agy-auth.md P1,P3; Perch AntigravityNativeTransport.swift, AntigravityBootstrap.swift)

E4. On the Cloud Code path, thinkingLevel maps low/medium/high to those strings and xhigh to the integer 100 — so xhigh IS reachable on the subscription path, unlike the public Argon API page which lists only low/medium/high. (Perch AntigravityRequestEnvelope.swift:56-61)

E5. The public metered API (api-key) and Vertex AI can use EITHER Interactions or generateContent. The Go SDK (google.golang.org/genai) ships both: client.Interactions and client.Models.GenerateContentStream. (SDK, research/gemini-mechanics)

E6. Gravity needs the full conversation on the client to do its own batched observation masking and structured compaction (PRD §13); that argues for sending contents each turn (stateless shape) regardless of API. (PRD CTX-2,CTX-3,CTX-5)

E7. Gemini ignores temperature/top_p/top_k and 400s on a prefilled model turn, on both APIs. Thought signatures must be preserved exactly on both. (research/gemini-mechanics)

E8. One developer; the harness must be benchmarkable on diolog-swe-bench (which routes Gemini via the Vercel AI Gateway, an OpenAI-compatible generateContent-shaped surface) and on Terminal-Bench/SWE-bench Pro. (PRD EVAL-3, MODEL-10)
