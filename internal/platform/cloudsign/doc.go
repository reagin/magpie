// Package cloudsign signs requests to cloud providers' APIs by hand, each
// as its own documentation and SDK make the signature, rather than with
// the SDKs: AWS Signature Version 4 (sigv4.go), Alibaba Cloud's
// ACS3-HMAC-SHA256 (acs3.go), Tencent Cloud's TC3-HMAC-SHA256 (tc3.go)
// and Volcengine's HMAC-SHA256 (volc.go). Each hashes the payload with
// Hash and derives its key with HMAC-SHA256.
package cloudsign
