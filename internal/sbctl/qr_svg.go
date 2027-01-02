package sbctl

import "sbctl/internal/qr"

func qrEncodeMatrix(text string) [][]bool { return qr.EncodeMatrix(text) }
func renderQRCodeSVG(text string) string  { return qr.RenderSVG(text) }
