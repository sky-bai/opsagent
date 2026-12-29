package app

type terminalCodeRule struct {
	Method int    `json:"method"`
	Code   *int   `json:"code"`
	Class  string `json:"class"`
}

// The categories below partition the uniquely matched replies of one service.
// Unknown means a present code was not listed for a configured method.
type terminalCodeSummary struct {
	Total            int `json:"total"`
	Success          int `json:"success"`
	Rejection        int `json:"rejection"`
	Parameter        int `json:"parameter"`
	Fault            int `json:"fault"`
	Unknown          int `json:"unknown"`
	MissingCode      int `json:"missing_code"`
	MissingMethod    int `json:"missing_method"`
	TransportFailed  int `json:"transport_failed"`
	TransportUnknown int `json:"transport_unknown"`
}

// A new codebook for each service prevents cross-service reuse of local
// method aliases. There is no implicit success code or wildcard rule.
func classifyTerminalCodes(rules []terminalCodeRule, replies []terminalRPCReply) (terminalCodeSummary, error) {
	if len(rules) > 2048 || len(replies) > 2048 {
		return terminalCodeSummary{}, errTerminalEvidence
	}
	books := make(map[int]map[int]string)
	for _, rule := range rules {
		if rule.Method < 1 || rule.Method > 65535 || rule.Code == nil || int(int32(*rule.Code)) != *rule.Code {
			return terminalCodeSummary{}, errTerminalEvidence
		}
		switch rule.Class {
		case "success", "rejection", "parameter", "fault":
		default:
			return terminalCodeSummary{}, errTerminalEvidence
		}
		if books[rule.Method] == nil {
			books[rule.Method] = make(map[int]string)
		}
		if _, exists := books[rule.Method][*rule.Code]; exists {
			return terminalCodeSummary{}, errTerminalEvidence
		}
		books[rule.Method][*rule.Code] = rule.Class
	}

	out := terminalCodeSummary{Total: len(replies)}
	for _, reply := range replies {
		if reply.Method < 1 || reply.Method > 65535 || (reply.Code != nil && int(int32(*reply.Code)) != *reply.Code) {
			return terminalCodeSummary{}, errTerminalEvidence
		}
		// Even a mapped success code is inconclusive if transport failed.
		switch reply.Transport {
		case "failed":
			out.TransportFailed++
			continue
		case "unknown":
			out.TransportUnknown++
			continue
		case "ok":
		default:
			return terminalCodeSummary{}, errTerminalEvidence
		}
		if reply.Code == nil {
			out.MissingCode++
			continue
		}
		book := books[reply.Method]
		if book == nil {
			out.MissingMethod++
			continue
		}
		switch book[*reply.Code] {
		case "success":
			out.Success++
		case "rejection":
			out.Rejection++
		case "parameter":
			out.Parameter++
		case "fault":
			out.Fault++
		default:
			out.Unknown++
		}
	}
	return out, nil
}
