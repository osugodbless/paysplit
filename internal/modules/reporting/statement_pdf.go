package reporting

import (
	"fmt"
	"io"
	"strings"

	"github.com/go-pdf/fpdf"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/money"
)

// pdfColumn is one column of the statement's table, widths in mm.
type pdfColumn struct {
	title string
	width float64
	align string
}

// The reference column fits a full uuid at the table's font size.
var pdfColumns = []pdfColumn{
	{"Date (Lagos)", 25, "L"},
	{"Reference", 56, "L"},
	{"Type", 26, "L"},
	{"Description", 70, "L"},
	{"To or from", 37, "L"},
	{"Status", 22, "L"},
	{"Amount", 37, "R"},
}

var pdfTypes = map[contracts.TransactionType]string{
	contracts.TransactionSalaryReceived:      "Salary received",
	contracts.TransactionWalletAllocation:    "To a wallet",
	contracts.TransactionBeneficiaryTransfer: "To a beneficiary",
}

// ngn formats kobo as naira for the PDF's core fonts, which have no naira
// sign: NGN 5,000.00.
func ngn(kobo int64) string {
	return strings.Replace(money.Kobo(kobo).String(), "₦", "NGN ", 1)
}

// writePDF writes the statement as an A4 landscape table, then the same
// totals as the CSV.
func (st statement) writePDF(w io.Writer) error {
	pdf := fpdf.New("L", "mm", "A4", "")
	pdf.SetCatalogSort(true)
	pdf.SetCreationDate(st.issued)
	pdf.SetModificationDate(st.issued)
	pdf.SetTitle("PaySplit statement", true)
	pdf.SetCreator("PaySplit", true)
	pdf.SetMargins(12, 12, 12)
	pdf.SetAutoPageBreak(true, 16)
	pdf.AliasNbPages("")
	tr := pdf.UnicodeTranslatorFromDescriptor("")
	last := st.to.AddDate(0, 0, -1)
	period := fmt.Sprintf("%s to %s", st.from.Format("2 January 2006"), last.Format("2 January 2006"))

	pdf.SetHeaderFunc(func() {
		pdf.SetFont("Helvetica", "B", 14)
		pdf.CellFormat(0, 7, "PaySplit statement", "", 1, "L", false, 0, "")
		pdf.SetFont("Helvetica", "", 9)
		pdf.CellFormat(0, 5, tr(period+". Issued "+st.issued.In(lagos).Format("2 January 2006 15:04")+" Lagos time."),
			"", 1, "L", false, 0, "")
		pdf.Ln(2)
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetFillColor(235, 235, 235)
		for _, c := range pdfColumns {
			pdf.CellFormat(c.width, 6, c.title, "B", 0, c.align, true, 0, "")
		}
		pdf.Ln(-1)
	})
	pdf.SetFooterFunc(func() {
		pdf.SetY(-12)
		pdf.SetFont("Helvetica", "", 7)
		pdf.CellFormat(0, 4, "Every successful transaction was checked against the ledger. Test mode: no real money moved.",
			"", 0, "L", false, 0, "")
		pdf.CellFormat(0, 4, fmt.Sprintf("Page %d of {nb}", pdf.PageNo()), "", 0, "R", false, 0, "")
	})
	pdf.AddPage()

	pdf.SetFont("Helvetica", "", 7.5)
	if len(st.rows) == 0 {
		pdf.CellFormat(0, 6, "No transactions in this period.", "", 1, "L", false, 0, "")
	}
	for _, r := range st.rows {
		party := r.DestinationName
		if r.Type == contracts.TransactionSalaryReceived {
			party = r.SourceName
		}
		status := string(r.Status)
		if r.FailureReason != "" {
			status += "*"
		}
		cells := []string{r.OccurredAt.In(lagos).Format("2006-01-02 15:04"), r.Reference, pdfTypes[r.Type], r.Description,
			party, status, ngn(r.Amount)}
		for i, c := range pdfColumns {
			pdf.CellFormat(c.width, 5, fit(pdf, tr(cells[i]), c.width-2), "B", 0, c.align, false, 0, "")
		}
		pdf.Ln(-1)
	}
	pdf.SetFont("Helvetica", "", 7)
	pdf.CellFormat(0, 5, "* failed or reversed: the money went back to the salary account.", "", 1, "L", false, 0, "")

	pdf.Ln(4)
	pdf.SetFont("Helvetica", "B", 10)
	pdf.CellFormat(0, 6, "Totals", "", 1, "L", false, 0, "")
	for _, t := range st.totalLines() {
		style := ""
		if t.name == "Total allocated" {
			style = "B"
		}
		pdf.SetFont("Helvetica", style, 9)
		pdf.CellFormat(90, 5, t.name, "B", 0, "L", false, 0, "")
		pdf.CellFormat(40, 5, ngn(t.amount), "B", 1, "R", false, 0, "")
	}
	pdf.SetFont("Helvetica", "", 7)
	pdf.CellFormat(0, 5, "Totals count only what succeeded. Transfers still waiting are listed but not counted.", "", 1, "L",
		false, 0, "")
	return pdf.Output(w)
}

// fit shortens s with an ellipsis until it is at most width mm wide.
func fit(pdf *fpdf.Fpdf, s string, width float64) string {
	if pdf.GetStringWidth(s) <= width {
		return s
	}
	for len(s) > 0 && pdf.GetStringWidth(s+"...") > width {
		s = s[:len(s)-1]
	}
	return s + "..."
}
