package mcpserver

import "github.com/yetone/magpie/internal/settings"

// SpeechPath is where the speech MCP server is served: speech to text
// and text to speech.
const SpeechPath = "/mcp/magpie/speech"

// SpeechServerName is the server's name, as its initialize and the
// Library name it.
const SpeechServerName = "magpie-speech"

const (
	SpeechToTextTool = "speech_to_text"
	TextToSpeechTool = "text_to_speech"
)

// SpeakTextMost is the longest text text_to_speech reads aloud in one
// call, in characters: what OpenAI's /v1/audio/speech takes.
const SpeakTextMost = 4096

// SpeakFormats are the audio formats text_to_speech answers in, the first
// its default.
var SpeakFormats = settings.SpeechFormats

// AudioFileMax is the largest audio the tool takes, however it is given
// (a file, a URL, a data URL): what OpenAI's /v1/audio/transcriptions
// takes.
const AudioFileMax = 25 << 20

// SpeechBody is how long a message to the server may be: the audio may
// come in it as a data URL, base64 a third larger than its bytes.
const SpeechBody = AudioFileMax/3*4 + 1<<20

// AudioTypes are the audio the tool reads, by extension, as the
// transcription APIs name them.
var AudioTypes = map[string]string{
	".flac": "audio/flac",
	".m4a":  "audio/mp4",
	".mp3":  "audio/mpeg",
	".mp4":  "audio/mp4",
	".mpeg": "audio/mpeg",
	".mpga": "audio/mpeg",
	".oga":  "audio/ogg",
	".ogg":  "audio/ogg",
	".opus": "audio/ogg",
	".wav":  "audio/wav",
	".webm": "audio/webm",
}

var SpeechToTextSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"audio": map[string]any{
			"type":        "string",
			"description": "The audio (flac, m4a, mp3, mp4, mpeg, ogg, wav or webm, up to 25 MB): an absolute path to a file on the computer magpie runs on, a file sent with the MCP router's upload_file (magpie-upload:<id>), an http(s) URL, or a data URL (data:audio/mpeg;base64,...).",
		},
		"language": map[string]any{
			"type":        "string",
			"description": "The language spoken, as an ISO-639-1 code (en, zh, ja). Optional: it makes the transcript faster and more accurate.",
		},
		"prompt": map[string]any{
			"type":        "string",
			"description": "Text that guides the transcript: names, terms and spellings it may contain, or the preceding part of a longer recording. Optional.",
		},
	},
	"required": []string{"audio"},
}

var TextToSpeechSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"text": map[string]any{
			"type":        "string",
			"description": "What to read aloud, up to 4096 characters.",
		},
		"voice": map[string]any{
			"type":        "string",
			"description": "The voice: one the model has (alloy, nova and the other OpenAI voices are read in the nearest voice of models that lack them). Optional: the user's default voice.",
		},
		"format": map[string]any{
			"type":        "string",
			"enum":        SpeakFormats,
			"description": "The audio file's format. Optional: the user's default (mp3 unless they changed it).",
		},
		"speed": map[string]any{
			"type":        "number",
			"minimum":     0.25,
			"maximum":     4,
			"description": "How fast to read, 1 the model's normal pace. Optional.",
		},
		"instructions": map[string]any{
			"type":        "string",
			"description": "How to read it: tone, emotion, accent or pace (\"warm and calm\"), for models that take it. Optional.",
		},
	},
	"required": []string{"text"},
}
