package handler

import (
	"context"
	"fmt"
	"strings"

	financev1 "github.com/innowebix/pkg/pb/finance/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FinanceServer) GenerateSAFT(ctx context.Context, req *financev1.GenerateSAFTRequest) (*financev1.GenerateSAFTResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" {
		return nil, status.Error(codes.Unauthenticated, "tenant context missing")
	}

	// Fetch chart of accounts
	coaRows, err := s.DB.QueryContext(ctx, `
		SELECT account_code, account_name, account_type, normal_balance
		FROM chart_of_accounts WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to fetch COA")
	}
	defer coaRows.Close()

	var coaXML strings.Builder
	for coaRows.Next() {
		var code, name, atype, nb string
		coaRows.Scan(&code, &name, &atype, &nb)
		coaXML.WriteString(fmt.Sprintf(`<Account><AccountCode>%s</AccountCode><AccountName>%s</AccountName><AccountType>%s</AccountType><NormalBalance>%s</NormalBalance></Account>`,
			escapeXML(code), escapeXML(name), escapeXML(atype), escapeXML(nb)))
	}

	// Fetch journal entries for the fiscal year
	jeRows, err := s.DB.QueryContext(ctx, `
		SELECT je.entry_number, je.entry_date::text, je.reference, je.description,
		       jel.account_id, coa.account_code, jel.debit_amount::text, jel.credit_amount::text
		FROM journal_entries je
		JOIN journal_entry_lines jel ON jel.journal_entry_id = je.id
		JOIN chart_of_accounts coa ON jel.account_id = coa.id
		WHERE je.tenant_id = $1 AND je.status = 'Posted'
		  AND EXTRACT(year FROM je.entry_date) = (SELECT year FROM fiscal_years WHERE id = $2)
		ORDER BY je.entry_date, je.entry_number`, tenantID, req.FiscalYearId)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to fetch journal entries")
	}
	defer jeRows.Close()

	var jeXML strings.Builder
	currentEntry := ""
	for jeRows.Next() {
		var entryNum, entryDate, ref, desc, acctID, acctCode, debit, credit string
		jeRows.Scan(&entryNum, &entryDate, &ref, &desc, &acctID, &acctCode, &debit, &credit)
		if currentEntry != entryNum {
			if currentEntry != "" {
				jeXML.WriteString("</JournalEntry>")
			}
			jeXML.WriteString(fmt.Sprintf(`<JournalEntry><EntryNumber>%s</EntryNumber><EntryDate>%s</EntryDate><Reference>%s</Reference><Description>%s</Description>`,
				entryNum, entryDate, escapeXML(ref), escapeXML(desc)))
			currentEntry = entryNum
		}
		jeXML.WriteString(fmt.Sprintf(`<Line><AccountCode>%s</AccountCode><Debit>%s</Debit><Credit>%s</Credit></Line>`,
			escapeXML(acctCode), debit, credit))
	}
	if currentEntry != "" {
		jeXML.WriteString("</JournalEntry>")
	}

	xml := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<SAFT>
  <Header><TenantID>%s</TenantID><FiscalYear>%s</FiscalYear></Header>
  <ChartOfAccounts>%s</ChartOfAccounts>
  <JournalEntries>%s</JournalEntries>
</SAFT>`, tenantID, req.FiscalYearId, coaXML.String(), jeXML.String())

	return &financev1.GenerateSAFTResponse{SaftXml: xml}, nil
}

func escapeXML(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, "\"", "&quot;")
	return s
}
