# Accounts, credits and setup (AUTH-17)

Three fundings, each meaning something different (§8.7):

- **Subscription (Cloud Code / `agy`)** funds the coding loop. `gty usage` reports
  real remaining quota per model (`remainingFraction`). Set up with
  `gty auth login` presenting as `agy`.
- **`api-key` with a Google AI plan** funds the Gemini API tools and Deep
  Research. Google AI Pro/Ultra grant monthly Cloud credits spendable via AI
  Studio; the plan does not include an API key — create one at
  <https://aistudio.google.com/apikey>, set up billing (a $5 minimum prepay is
  required even with credits) at <https://aistudio.google.com/billing>, and claim
  the monthly credits in AI Studio.
- **`api-key` free tier** has rate limits only and cannot run the paid tools.

The exact credit amounts and limits are read from Google's live pages at build
time, not hard-coded here, because they change.
