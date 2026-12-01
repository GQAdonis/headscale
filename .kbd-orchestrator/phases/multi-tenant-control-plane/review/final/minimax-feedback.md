Your previous reply could not be parsed. Reply with ONE JSON object and nothing else: no prose before or after, no markdown code fences, no <think> blocks. Shape:
{"verdict":"PASS"|"BLOCK","findings":[{"severity":"CRITICAL"|"WARNING"|"SUGGESTION","file":"<path>","line":<int or null>,"claim":"...","evidence":"...","suggested_fix":"..."}]}
verdict is BLOCK iff any finding is CRITICAL. An empty findings array is allowed only if you found nothing.
