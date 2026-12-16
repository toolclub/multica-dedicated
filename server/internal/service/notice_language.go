package service

import "context"

// noticeLanguageKey carries the request's preferred language into the service
// layer, which writes durable system notices on an issue. HTTP handlers set it
// from Accept-Language; without it the notice falls back to English.
type noticeLanguageKey struct{}

func WithNoticeLanguage(ctx context.Context, acceptLanguage string) context.Context {
	return context.WithValue(ctx, noticeLanguageKey{}, acceptLanguage)
}

func NoticeLanguage(ctx context.Context) string {
	if ctx == nil {
		return "en"
	}
	if lang, ok := ctx.Value(noticeLanguageKey{}).(string); ok {
		return lang
	}
	return "en"
}
