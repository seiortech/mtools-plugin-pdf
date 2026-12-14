package pdf

import (
	"context"
	"fmt"
	"image/color"
	"strings"
	"time"

	pdfeng "github.com/seiortech/mtools-plugin-pdf/internal/pdf"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildSignProSectionLocked() []pluginapi.UINode {
	var nodes []pluginapi.UINode

	nodes = append(nodes,
		liveNode("pdf.sign.pro_hdr", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       u.t("pdfsign.pro_stamps_hdr", "Quick Stamps & Verification"),
			FontSize:   13,
			FontWeight: 700,
		}),
		liveNode("pdf.sign.stamps_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:  6,
			Wrap: true,
		},
			liveNode("pdf.sign.stamp_approved", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    "APPROVED",
				Variant:  "secondary",
				Height:   36,
				Disabled: u.signFile == nil || u.signExporting,
			}),
			liveNode("pdf.sign.stamp_confidential", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    "CONFIDENTIAL",
				Variant:  "secondary",
				Height:   36,
				Disabled: u.signFile == nil || u.signExporting,
			}),
			liveNode("pdf.sign.stamp_draft", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    "DRAFT",
				Variant:  "secondary",
				Height:   36,
				Disabled: u.signFile == nil || u.signExporting,
			}),
			liveNode("pdf.sign.stamp_paid", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    "PAID",
				Variant:  "secondary",
				Height:   36,
				Disabled: u.signFile == nil || u.signExporting,
			}),
			liveNode("pdf.sign.stamp_received", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    "RECEIVED",
				Variant:  "secondary",
				Height:   36,
				Disabled: u.signFile == nil || u.signExporting,
			}),
		),
		liveNode("pdf.sign.stamp_custom_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   6,
			Align: "center",
		},
			liveNode("pdf.sign.stamp_custom_text", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Placeholder: u.t("pdfsign.stamp_custom_ph", "Custom stamp text..."),
				Value:       u.signStampText,
				Grow:        true,
			}),
			liveNode("pdf.sign.stamp_custom_place", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("pdfsign.stamp_place", "Stamp"),
				Variant:  "secondary",
				Height:   36,
				Disabled: u.signFile == nil || u.signExporting || strings.TrimSpace(u.signStampText) == "",
			}),
		),
		liveNode("pdf.sign.stamp_date", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
			Label:    u.t("pdfsign.stamp_include_date", "Include timestamp on stamp"),
			Checked:  u.signStampDate,
			Disabled: u.signExporting,
		}),
		liveNode("pdf.sign.audit_trail_toggle", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
			Label:    u.t("pdfsign.audit_trail_toggle", "Append Signing Audit Certificate page"),
			Checked:  u.signAuditTrail,
			Disabled: u.signExporting,
		}),
		liveNode("pdf.sign.verify_btn", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("pdfsign.verify_btn", "Verify Digital Signatures"),
			Variant:  "secondary",
			Height:   36,
			Disabled: u.signFile == nil || u.signExporting,
		}),
	)

	if u.signVerifyErr != "" {
		nodes = append(nodes, statusBox("pdf.sign.verify_err", "danger", u.t("pdf.status_error", "ERROR"), safeUIText(u.signVerifyErr, 240)))
	} else if u.signVerifyRan {
		if len(u.signVerifyResults) == 0 {
			nodes = append(nodes, statusBox("pdf.sign.verify_none", "muted", u.t("pdfsign.verify_hdr", "SIGNATURES"), u.t("pdfsign.verify_none", "No cryptographic digital signatures found.")))
		} else {
			for i, vr := range u.signVerifyResults {
				tone := "accent"
				if !vr.Valid {
					tone = "danger"
				}
				nodes = append(nodes, statusBox(fmt.Sprintf("pdf.sign.verify_res_%d", i), tone, safeUIText(vr.Status, 24), safeUIText(fmt.Sprintf("%s · %s", vr.FieldName, vr.Signer), 160)))
			}
		}
	}

	return nodes
}

func (u *LiveUI) placeStampKindLocked(kind pdfeng.StampKind, custom string, session *pluginapi.UISession) bool {
	if u.signFile == nil || u.signExporting {
		return false
	}
	ink := color.RGBA{R: 0xB9, G: 0x1C, B: 0x1C, A: 255}
	if kind == pdfeng.StampApproved || kind == pdfeng.StampPaid {
		ink = color.RGBA{R: 0x2F, G: 0x5E, B: 0x3A, A: 255}
	} else if kind == pdfeng.StampReceived {
		ink = color.RGBA{R: 0x1D, G: 0x4E, B: 0xD8, A: 255}
	}
	img := pdfeng.BuildStampImage(kind, custom, u.signStampDate, time.Now(), ink)
	dims := u.signPageDimsAtLocked(u.currentPage)
	sigW, sigH := defaultPlacementSize(img)
	x := (dims.W - sigW) / 2
	y := dims.H*0.35 - sigH/2
	u.placeSignatureAtLocked(img, "stamp:"+string(kind), u.currentPage, x, y, session)
	return true
}

func (u *LiveUI) handleSignProEventLocked(_ context.Context, ev pluginapi.UIEvent, session *pluginapi.UISession) bool {
	switch ev.Node {
	case "pdf.sign.stamp_approved":
		if ev.Kind == pluginapi.UIEventClick {
			return u.placeStampKindLocked(pdfeng.StampApproved, "", session)
		}
	case "pdf.sign.stamp_confidential":
		if ev.Kind == pluginapi.UIEventClick {
			return u.placeStampKindLocked(pdfeng.StampConfidential, "", session)
		}
	case "pdf.sign.stamp_draft":
		if ev.Kind == pluginapi.UIEventClick {
			return u.placeStampKindLocked(pdfeng.StampDraft, "", session)
		}
	case "pdf.sign.stamp_paid":
		if ev.Kind == pluginapi.UIEventClick {
			return u.placeStampKindLocked(pdfeng.StampPaid, "", session)
		}
	case "pdf.sign.stamp_received":
		if ev.Kind == pluginapi.UIEventClick {
			return u.placeStampKindLocked(pdfeng.StampReceived, "", session)
		}
	case "pdf.sign.stamp_custom_text":
		if ev.Kind == pluginapi.UIEventChange {
			u.signStampText = ev.Value
			return false
		}
	case "pdf.sign.stamp_custom_place":
		if ev.Kind == pluginapi.UIEventClick && strings.TrimSpace(u.signStampText) != "" {
			return u.placeStampKindLocked(pdfeng.StampCustom, u.signStampText, session)
		}
	case "pdf.sign.stamp_date":
		if ev.Kind == pluginapi.UIEventChange {
			u.signStampDate = strings.EqualFold(strings.TrimSpace(ev.Value), "true")
			return true
		}
	case "pdf.sign.audit_trail_toggle":
		if ev.Kind == pluginapi.UIEventChange {
			u.signAuditTrail = strings.EqualFold(strings.TrimSpace(ev.Value), "true")
			return true
		}
	case "pdf.sign.verify_btn":
		if ev.Kind == pluginapi.UIEventClick && u.signFile != nil {
			path := u.signFile.Path
			u.signVerifyErr = ""
			sCtx := u.sessionCtx
			if sCtx == nil {
				sCtx = context.Background()
			}
			u.workerWG.Add(1)
			go func() {
				defer u.workerWG.Done()
				res, err := pdfeng.VerifyPDFSignatures(sCtx, path)
				u.mu.Lock()
				u.signVerifyRan = true
				if err != nil {
					u.signVerifyErr = u.mapPDFErrorLocked(err)
				} else {
					u.signVerifyResults = res
				}
				u.mu.Unlock()
				_ = u.renderAndSend(session)
			}()
			return true
		}
	}
	return false
}
