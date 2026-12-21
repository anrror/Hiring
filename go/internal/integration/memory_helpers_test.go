package integration

import memoryapp "github.com/anrror/Hiring/go/internal/memory/application"

// memoryCreateReq and memoryUpdateReq keep the memory tests readable without
// repeatedly spelling out the application request structs.
func memoryCreateReq(kind, title, content string) memoryapp.CreateRequest {
	return memoryapp.CreateRequest{Kind: kind, Title: title, Content: content}
}

func memoryUpdateReq(title, content *string, active *bool) memoryapp.UpdateRequest {
	return memoryapp.UpdateRequest{Title: title, Content: content, Active: active}
}
