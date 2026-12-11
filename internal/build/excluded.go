package build

// Exclusion is one operation left out of the SDKs, with the reason.
type Exclusion struct {
	OperationID string
	Reason      string
}

// excludedTags drops every operation carrying the tag as its first tag.
var excludedTags = map[string]string{
	"Webhooks": "webhook receiver: called by third-party services (SmartThings, Google Cloud Scheduler), not by SDK users",
	"Tuya":     "Tuya-specific provider onboarding, used only by the Tuya integration flow",
}

// Excluded lists the operations the SDKs do not expose. Token, device-authorization,
// dynamic client registration and well-known metadata operations stay in.
var Excluded = []Exclusion{
	{"getMetrics", "Prometheus scrape endpoint (text/plain) for infrastructure monitoring, not an API call"},
	{"pushToMessageGateway", "device-side message gateway: plugins and devices push here, SDK users send with sendMessage"},
	{"beginOAuthAuthorization", "browser-only OAuth UI step (302 redirect to the consent page)"},
	{"completeOAuthConsent", "browser-only OAuth UI step (consent page submits the user's decision)"},
	{"getPendingOAuthConsent", "browser-only OAuth UI step (consent page reads the pending request)"},
	{"deliverOAuthAuthorizationResponse", "browser-only OAuth UI step (302 redirect back to the client)"},
	{"handleOAuthCallback", "browser-only OAuth UI step (identity-provider callback, e.g. Sign in with Apple)"},
}

// exclusionReason returns why an operation is excluded, or "" when it is kept.
func exclusionReason(operationID, firstTag string) string {
	if r, ok := excludedTags[firstTag]; ok {
		return r
	}
	for _, e := range Excluded {
		if e.OperationID == operationID {
			return e.Reason
		}
	}
	return ""
}
