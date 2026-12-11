// Package speech asks the vendors whose speech APIs aren't OpenAI's in
// their own shapes: text to speech (SpeakAt) and speech to text (HearAt)
// on DashScope's qwen-audio models, at Volcengine's openspeech for an
// Agent Plan, and on Gemini's generateContent. Each is a media.Ask the
// gateway sends in place of OpenAI's /audio/speech or
// /audio/transcriptions request; any other provider is asked there as the
// request came. Picking the model, masking, routing and recording usage
// stay with the gateway. One file to each vendor.
package speech
