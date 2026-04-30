package handler

import (
	"context"
	"log"
	"math/big"
	"time"
	"database/sql"

	hcmv1 "github.com/innowebix/pkg/pb/hcm/v1"
	"github.com/innowebix/pkg/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type HCMServer struct {
	hcmv1.UnimplementedHCMServiceServer
	DB *sql.DB
}

func NewHCMServer(db *sql.DB) *HCMServer {
	return &HCMServer{DB: db}
}

func (s *HCMServer) CreateDepartment(ctx context.Context, req *hcmv1.CreateDepartmentRequest) (*hcmv1.CreateDepartmentResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }
	var d hcmv1.Department
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO departments (tenant_id, department_code, department_name, parent_department_id)
		VALUES ($1, $2, $3, NULLIF($4,'')::UUID)
		RETURNING id, tenant_id, department_code, department_name, COALESCE(parent_department_id::text,''), COALESCE(manager_employee_id::text,''), is_active`,
		tenantID, req.DepartmentCode, req.DepartmentName, req.ParentDepartmentId,
	).Scan(&d.Id, &d.TenantId, &d.DepartmentCode, &d.DepartmentName, &d.ParentDepartmentId, &d.ManagerEmployeeId, &d.IsActive)
	if err != nil { return nil, status.Errorf(codes.Internal, "failed to create department: %v", err) }
	return &hcmv1.CreateDepartmentResponse{Department: &d}, nil
}

func (s *HCMServer) ListDepartments(ctx context.Context, req *hcmv1.ListDepartmentsRequest) (*hcmv1.ListDepartmentsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, tenant_id, department_code, department_name, COALESCE(parent_department_id::text,''), COALESCE(manager_employee_id::text,''), is_active
		FROM departments WHERE tenant_id = $1`, tenantID)
	if err != nil { return nil, status.Error(codes.Internal, "failed to list departments") }
	defer rows.Close()
	var deps []*hcmv1.Department
	for rows.Next() {
		var d hcmv1.Department
		rows.Scan(&d.Id, &d.TenantId, &d.DepartmentCode, &d.DepartmentName, &d.ParentDepartmentId, &d.ManagerEmployeeId, &d.IsActive)
		deps = append(deps, &d)
	}
	return &hcmv1.ListDepartmentsResponse{Departments: deps}, nil
}

func (s *HCMServer) CreatePosition(ctx context.Context, req *hcmv1.CreatePositionRequest) (*hcmv1.CreatePositionResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }
	var p hcmv1.Position
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO positions (tenant_id, position_code, position_title, department_id, grade_level, salary_min, salary_max)
		VALUES ($1, $2, $3, NULLIF($4,'')::UUID, NULLIF($5,''), NULLIF($6,'')::numeric, NULLIF($7,'')::numeric)
		RETURNING id, tenant_id, position_code, position_title, COALESCE(department_id::text,''), COALESCE(grade_level,''), COALESCE(salary_min::text,'0'), COALESCE(salary_max::text,'0'), is_active`,
		tenantID, req.PositionCode, req.PositionTitle, req.DepartmentId, req.GradeLevel, req.SalaryMin, req.SalaryMax,
	).Scan(&p.Id, &p.TenantId, &p.PositionCode, &p.PositionTitle, &p.DepartmentId, &p.GradeLevel, &p.SalaryMin, &p.SalaryMax, &p.IsActive)
	if err != nil { return nil, status.Errorf(codes.Internal, "failed to create position: %v", err) }
	return &hcmv1.CreatePositionResponse{Position: &p}, nil
}

func (s *HCMServer) ListPositions(ctx context.Context, req *hcmv1.ListPositionsRequest) (*hcmv1.ListPositionsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, tenant_id, position_code, position_title, COALESCE(department_id::text,''), COALESCE(grade_level,''), COALESCE(salary_min::text,'0'), COALESCE(salary_max::text,'0'), is_active
		FROM positions WHERE tenant_id = $1`, tenantID)
	if err != nil { return nil, status.Error(codes.Internal, "failed to list positions") }
	defer rows.Close()
	var poss []*hcmv1.Position
	for rows.Next() {
		var p hcmv1.Position
		rows.Scan(&p.Id, &p.TenantId, &p.PositionCode, &p.PositionTitle, &p.DepartmentId, &p.GradeLevel, &p.SalaryMin, &p.SalaryMax, &p.IsActive)
		poss = append(poss, &p)
	}
	return &hcmv1.ListPositionsResponse{Positions: poss}, nil
}

func (s *HCMServer) CreateEmployee(ctx context.Context, req *hcmv1.CreateEmployeeRequest) (*hcmv1.CreateEmployeeResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }
	var emp hcmv1.Employee
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO employees (tenant_id, employee_code, first_name, last_name, email, phone, hire_date, department_id, position_id, manager_id, payment_method, bank_account_number, tax_id)
		VALUES ($1, $2, $3, $4, NULLIF($5,''), NULLIF($6,''), NULLIF($7,'')::date, NULLIF($8,'')::UUID, NULLIF($9,'')::UUID, NULLIF($10,'')::UUID, NULLIF($11,''), NULLIF($12,''), NULLIF($13,''))
		RETURNING id, tenant_id, employee_code, first_name, last_name, COALESCE(email,''), COALESCE(phone,''), COALESCE(hire_date::text,''), COALESCE(termination_date::text,''), COALESCE(department_id::text,''), COALESCE(position_id::text,''), COALESCE(manager_id::text,''), employment_status, COALESCE(payment_method,''), COALESCE(bank_account_number,''), COALESCE(tax_id,'')`,
		tenantID, req.EmployeeCode, req.FirstName, req.LastName, req.Email, req.Phone, req.HireDate, req.DepartmentId, req.PositionId, req.ManagerId, req.PaymentMethod, req.BankAccountNumber, req.TaxId,
	).Scan(&emp.Id, &emp.TenantId, &emp.EmployeeCode, &emp.FirstName, &emp.LastName, &emp.Email, &emp.Phone, &emp.HireDate, &emp.TerminationDate, &emp.DepartmentId, &emp.PositionId, &emp.ManagerId, &emp.EmploymentStatus, &emp.PaymentMethod, &emp.BankAccountNumber, &emp.TaxId)
	if err != nil { return nil, status.Errorf(codes.Internal, "failed to create employee: %v", err) }
	return &hcmv1.CreateEmployeeResponse{Employee: &emp}, nil
}

func (s *HCMServer) ListEmployees(ctx context.Context, req *hcmv1.ListEmployeesRequest) (*hcmv1.ListEmployeesResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, tenant_id, employee_code, first_name, last_name, COALESCE(email,''), COALESCE(phone,''), COALESCE(hire_date::text,''), COALESCE(termination_date::text,''), COALESCE(department_id::text,''), COALESCE(position_id::text,''), COALESCE(manager_id::text,''), employment_status, COALESCE(payment_method,''), COALESCE(bank_account_number,''), COALESCE(tax_id,'')
		FROM employees WHERE tenant_id = $1`, tenantID)
	if err != nil { return nil, status.Error(codes.Internal, "failed to list employees") }
	defer rows.Close()
	var emps []*hcmv1.Employee
	for rows.Next() {
		var e hcmv1.Employee
		rows.Scan(&e.Id, &e.TenantId, &e.EmployeeCode, &e.FirstName, &e.LastName, &e.Email, &e.Phone, &e.HireDate, &e.TerminationDate, &e.DepartmentId, &e.PositionId, &e.ManagerId, &e.EmploymentStatus, &e.PaymentMethod, &e.BankAccountNumber, &e.TaxId)
		emps = append(emps, &e)
	}
	return &hcmv1.ListEmployeesResponse{Employees: emps}, nil
}

func (s *HCMServer) CreateSalaryComponent(ctx context.Context, req *hcmv1.CreateSalaryComponentRequest) (*hcmv1.CreateSalaryComponentResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }
	var sc hcmv1.SalaryComponent
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO salary_components (tenant_id, component_code, component_name, component_type, calculation_rule, is_taxable)
		VALUES ($1, $2, $3, $4, COALESCE(NULLIF($5,'')::jsonb, '{}'::jsonb), $6)
		RETURNING id, tenant_id, component_code, component_name, component_type, calculation_rule::text, is_taxable, is_active`,
		tenantID, req.ComponentCode, req.ComponentName, req.ComponentType, req.CalculationRule, req.IsTaxable,
	).Scan(&sc.Id, &sc.TenantId, &sc.ComponentCode, &sc.ComponentName, &sc.ComponentType, &sc.CalculationRule, &sc.IsTaxable, &sc.IsActive)
	if err != nil { return nil, status.Errorf(codes.Internal, "failed to create salary component: %v", err) }
	return &hcmv1.CreateSalaryComponentResponse{Component: &sc}, nil
}

func (s *HCMServer) ListSalaryComponents(ctx context.Context, req *hcmv1.ListSalaryComponentsRequest) (*hcmv1.ListSalaryComponentsResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, tenant_id, component_code, component_name, component_type, calculation_rule::text, is_taxable, is_active
		FROM salary_components WHERE tenant_id = $1`, tenantID)
	if err != nil { return nil, status.Error(codes.Internal, "failed to list salary components") }
	defer rows.Close()
	var comps []*hcmv1.SalaryComponent
	for rows.Next() {
		var c hcmv1.SalaryComponent
		rows.Scan(&c.Id, &c.TenantId, &c.ComponentCode, &c.ComponentName, &c.ComponentType, &c.CalculationRule, &c.IsTaxable, &c.IsActive)
		comps = append(comps, &c)
	}
	return &hcmv1.ListSalaryComponentsResponse{Components: comps}, nil
}

func (s *HCMServer) AssignEmployeeSalary(ctx context.Context, req *hcmv1.AssignEmployeeSalaryRequest) (*hcmv1.AssignEmployeeSalaryResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }
	var es hcmv1.EmployeeSalary
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO employee_salaries (tenant_id, employee_id, component_id, amount, effective_from, effective_to)
		VALUES ($1, $2, $3, $4, NULLIF($5,'')::date, NULLIF($6,'')::date)
		RETURNING id, employee_id, component_id, amount::text, COALESCE(currency_code,'USD'), COALESCE(effective_from::text,''), COALESCE(effective_to::text,'')`,
		tenantID, req.EmployeeId, req.ComponentId, req.Amount, req.EffectiveFrom, req.EffectiveTo,
	).Scan(&es.Id, &es.EmployeeId, &es.ComponentId, &es.Amount, &es.CurrencyCode, &es.EffectiveFrom, &es.EffectiveTo)
	if err != nil { return nil, status.Errorf(codes.Internal, "failed to assign salary: %v", err) }
	return &hcmv1.AssignEmployeeSalaryResponse{Salary: &es}, nil
}

func (s *HCMServer) ListEmployeeSalaries(ctx context.Context, req *hcmv1.ListEmployeeSalariesRequest) (*hcmv1.ListEmployeeSalariesResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }
	rows, err := s.DB.QueryContext(ctx, `
		SELECT es.id, es.employee_id, es.component_id, es.amount::text, COALESCE(es.currency_code,'USD'), COALESCE(es.effective_from::text,''), COALESCE(es.effective_to::text,'')
		FROM employee_salaries es
		JOIN employees e ON es.employee_id = e.id
		WHERE e.tenant_id = $1 AND es.employee_id = $2`, tenantID, req.EmployeeId)
	if err != nil { return nil, status.Error(codes.Internal, "failed to list employee salaries") }
	defer rows.Close()
	var salaries []*hcmv1.EmployeeSalary
	for rows.Next() {
		var s hcmv1.EmployeeSalary
		rows.Scan(&s.Id, &s.EmployeeId, &s.ComponentId, &s.Amount, &s.CurrencyCode, &s.EffectiveFrom, &s.EffectiveTo)
		salaries = append(salaries, &s)
	}
	return &hcmv1.ListEmployeeSalariesResponse{Salaries: salaries}, nil
}

func (s *HCMServer) RunPayroll(ctx context.Context, req *hcmv1.RunPayrollRequest) (*hcmv1.RunPayrollResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }

	// Ensure GL accounts exist using EXACT account_code (not fuzzy name)
	ensureByCode := func(code, name, acctType, normalBalance string) string {
		var id string
		_ = s.DB.QueryRowContext(ctx, `SELECT id FROM chart_of_accounts WHERE tenant_id = $1 AND account_code = $2`, tenantID, code).Scan(&id)
		if id == "" {
			_ = s.DB.QueryRowContext(ctx, `INSERT INTO chart_of_accounts (tenant_id, account_code, account_name, account_type, normal_balance) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (tenant_id, account_code) DO UPDATE SET account_name = $3 RETURNING id`,
				tenantID, code, name, acctType, normalBalance).Scan(&id)
		}
		return id
	}

	salaryExpenseAcct := ensureByCode("6000", "Salary Expense", "Expense", "Debit")
	netPayLiabilityAcct := ensureByCode("2200", "Net Pay Payable", "Liability", "Credit")
	deductionPayableAcct := ensureByCode("2210", "Payroll Deductions Payable", "Liability", "Credit")

	log.Printf("Payroll accounts: expense=%s netPay=%s deductions=%s", salaryExpenseAcct, netPayLiabilityAcct, deductionPayableAcct)

	// Create payroll run header
	var runID string
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO payroll_runs (tenant_id, period_year, period_month, run_date)
		VALUES ($1, $2, $3, CURRENT_DATE)
		RETURNING id`, tenantID, req.PeriodYear, req.PeriodMonth).Scan(&runID)
	if err != nil { return nil, status.Error(codes.Internal, "failed to create payroll run") }

	// Fetch employee salaries
	rows, err := s.DB.QueryContext(ctx, `
		SELECT e.id, e.first_name || ' ' || e.last_name, sc.id, sc.component_name, es.amount::text, sc.component_type
		FROM employees e
		JOIN employee_salaries es ON es.employee_id = e.id AND es.effective_from <= CURRENT_DATE AND (es.effective_to IS NULL OR es.effective_to >= CURRENT_DATE)
		JOIN salary_components sc ON es.component_id = sc.id
		WHERE e.tenant_id = $1 AND e.employment_status = 'Active'`, tenantID)
	if err != nil { return nil, status.Error(codes.Internal, "failed to fetch employee salaries") }
	defer rows.Close()

	type payrollLine struct {
		employeeID, employeeName, componentID, componentName, amount, compType string
	}
	var lines []payrollLine
	totalEarnings := new(big.Rat)
	totalDeductions := new(big.Rat)
	totalEmployerContrib := new(big.Rat)

	for rows.Next() {
		var l payrollLine
		if err := rows.Scan(&l.employeeID, &l.employeeName, &l.componentID, &l.componentName, &l.amount, &l.compType); err != nil {
			return nil, status.Error(codes.Internal, "failed to scan employee salary")
		}
		lines = append(lines, l)
		amt, _ := new(big.Rat).SetString(l.amount)
		switch l.compType {
		case "Earning":
			totalEarnings.Add(totalEarnings, amt)
		case "Deduction":
			totalDeductions.Add(totalDeductions, amt)
		case "EmployerContribution":
			totalEmployerContrib.Add(totalEmployerContrib, amt)
		}
	}
	rows.Close()

	if len(lines) == 0 {
		return &hcmv1.RunPayrollResponse{
			PayrollRun: &hcmv1.PayrollRun{
				Id: runID, TenantId: tenantID, PeriodYear: req.PeriodYear, PeriodMonth: req.PeriodMonth,
				RunDate: time.Now().Format("2006-01-02"), Status: "Posted",
			},
		}, nil
	}

	// Transaction
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return nil, status.Error(codes.Internal, "failed to begin transaction") }
	defer tx.Rollback()

	for _, l := range lines {
		_, err = tx.ExecContext(ctx, `INSERT INTO payroll_lines (payroll_run_id, employee_id, component_id, amount) VALUES ($1, $2, $3, $4)`,
			runID, l.employeeID, l.componentID, l.amount)
		if err != nil { log.Printf("payroll line insert error: %v", err); return nil, status.Errorf(codes.Internal, "payroll line: %v", err) }
	}

	netPay := new(big.Rat).Sub(totalEarnings, totalDeductions)
	grossSalaryExpense := new(big.Rat).Add(totalEarnings, totalEmployerContrib)

	entryDate := time.Now().Format("2006-01-02")
	var periodID string
	_ = tx.QueryRowContext(ctx, `
		SELECT fp.id FROM fiscal_periods fp
		JOIN fiscal_years fy ON fp.fiscal_year_id = fy.id
		WHERE fy.tenant_id = $1 AND fp.is_open AND $2 BETWEEN fp.start_date AND fp.end_date`,
		tenantID, entryDate).Scan(&periodID)

	var entryNumber int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO tenant_sequences (tenant_id, sequence_name, current_value)
		VALUES ($1, 'journal_entry_number', 1)
		ON CONFLICT (tenant_id, sequence_name) DO UPDATE SET current_value = tenant_sequences.current_value + 1
		RETURNING current_value`, tenantID).Scan(&entryNumber)
	if err != nil { log.Printf("sequence error: %v", err); return nil, status.Errorf(codes.Internal, "sequence: %v", err) }

	var journalID string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO journal_entries (tenant_id, entry_number, fiscal_period_id, entry_date, reference, description, source_type)
		VALUES ($1, $2, $3, $4, $5, 'Payroll run', 'payroll')
		RETURNING id`,
		tenantID, entryNumber, periodID, entryDate, runID).Scan(&journalID)
	if err != nil { log.Printf("journal entry error: %v", err); return nil, status.Errorf(codes.Internal, "journal entry: %v", err) }

	// Journal lines
	_, err = tx.ExecContext(ctx, `INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description) VALUES ($1, $2, $3, 0, 'Payroll expense')`,
		journalID, salaryExpenseAcct, ratDecimal(grossSalaryExpense))
	if err != nil { log.Printf("expense line: %v", err); return nil, status.Errorf(codes.Internal, "expense line: %v", err) }

	_, err = tx.ExecContext(ctx, `INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description) VALUES ($1, $2, 0, $3, 'Net pay')`,
		journalID, netPayLiabilityAcct, ratDecimal(netPay))
	if err != nil { log.Printf("net pay line: %v", err); return nil, status.Errorf(codes.Internal, "net pay line: %v", err) }

	if totalDeductions.Sign() > 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description) VALUES ($1, $2, 0, $3, 'Payroll deductions')`,
			journalID, deductionPayableAcct, ratDecimal(totalDeductions))
		if err != nil { log.Printf("deductions line: %v", err); return nil, status.Errorf(codes.Internal, "deductions line: %v", err) }
	}
	if totalEmployerContrib.Sign() > 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO journal_entry_lines (journal_entry_id, account_id, debit_amount, credit_amount, description) VALUES ($1, $2, 0, $3, 'Employer contributions')`,
			journalID, deductionPayableAcct, ratDecimal(totalEmployerContrib))
		if err != nil { log.Printf("employer line: %v", err); return nil, status.Errorf(codes.Internal, "employer line: %v", err) }
	}

	// Balance check
	var dr, cr string
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(debit_amount),0)::text, COALESCE(SUM(credit_amount),0)::text FROM journal_entry_lines WHERE journal_entry_id = $1`, journalID).Scan(&dr, &cr)
	if err != nil { log.Printf("balance query: %v", err); return nil, status.Errorf(codes.Internal, "balance query: %v", err) }
	drRat, _ := new(big.Rat).SetString(dr)
	crRat, _ := new(big.Rat).SetString(cr)
	if drRat.Cmp(crRat) != 0 {
		log.Printf("unbalanced: dr=%s cr=%s", dr, cr)
		return nil, status.Error(codes.InvalidArgument, "payroll journal entry unbalanced")
	}

	_, err = tx.ExecContext(ctx, `UPDATE journal_entries SET status = 'Posted', posted_at = now() WHERE id = $1`, journalID)
	if err != nil { log.Printf("post error: %v", err); return nil, status.Errorf(codes.Internal, "post: %v", err) }

	_, err = tx.ExecContext(ctx, `
		INSERT INTO account_balances (tenant_id, account_id, fiscal_year, period_number, period_debit, period_credit)
		SELECT je.tenant_id, jel.account_id, EXTRACT(year FROM je.entry_date)::int, EXTRACT(month FROM je.entry_date)::int,
			SUM(jel.debit_amount), SUM(jel.credit_amount)
		FROM journal_entries je JOIN journal_entry_lines jel ON je.id = jel.journal_entry_id
		WHERE je.id = $1
		GROUP BY je.tenant_id, jel.account_id, EXTRACT(year FROM je.entry_date), EXTRACT(month FROM je.entry_date)
		ON CONFLICT (tenant_id, account_id, fiscal_year, period_number) DO UPDATE SET
			period_debit = account_balances.period_debit + EXCLUDED.period_debit,
			period_credit = account_balances.period_credit + EXCLUDED.period_credit`,
		journalID)
	if err != nil { log.Printf("balance update: %v", err); return nil, status.Errorf(codes.Internal, "balance update: %v", err) }

	_, err = tx.ExecContext(ctx, `UPDATE payroll_runs SET status = 'Posted', journal_entry_id = $1 WHERE id = $2`, journalID, runID)
	if err != nil { log.Printf("run update: %v", err); return nil, status.Errorf(codes.Internal, "run update: %v", err) }

	if err := tx.Commit(); err != nil { log.Printf("commit: %v", err); return nil, status.Errorf(codes.Internal, "commit: %v", err) }

	log.Printf("Payroll run %s posted successfully", runID)
	return &hcmv1.RunPayrollResponse{
		PayrollRun: &hcmv1.PayrollRun{
			Id: runID, TenantId: tenantID, PeriodYear: req.PeriodYear, PeriodMonth: req.PeriodMonth,
			RunDate: time.Now().Format("2006-01-02"), Status: "Posted", JournalEntryId: journalID,
		},
	}, nil
}

func (s *HCMServer) GetPayrollRun(ctx context.Context, req *hcmv1.GetPayrollRunRequest) (*hcmv1.GetPayrollRunResponse, error) {
	tenantID := auth.GetTenantID(ctx)
	if tenantID == "" { return nil, status.Error(codes.Unauthenticated, "tenant context missing") }
	var run hcmv1.PayrollRun
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, tenant_id, period_year, period_month, run_date::text, status, COALESCE(journal_entry_id::text,'')
		FROM payroll_runs WHERE id = $1 AND tenant_id = $2`,
		req.PayrollRunId, tenantID).Scan(&run.Id, &run.TenantId, &run.PeriodYear, &run.PeriodMonth, &run.RunDate, &run.Status, &run.JournalEntryId)
	if err != nil { return nil, status.Error(codes.NotFound, "payroll run not found") }

	linesRows, _ := s.DB.QueryContext(ctx, `
		SELECT pl.employee_id, e.first_name || ' ' || e.last_name, pl.component_id, sc.component_name, pl.amount::text
		FROM payroll_lines pl
		JOIN employees e ON pl.employee_id = e.id
		JOIN salary_components sc ON pl.component_id = sc.id
		WHERE pl.payroll_run_id = $1`, req.PayrollRunId)
	if linesRows != nil {
		defer linesRows.Close()
		var details []*hcmv1.PayrollLineDetail
		for linesRows.Next() {
			var d hcmv1.PayrollLineDetail
			linesRows.Scan(&d.EmployeeId, &d.EmployeeName, &d.ComponentId, &d.ComponentName, &d.Amount)
			details = append(details, &d)
		}
		return &hcmv1.GetPayrollRunResponse{PayrollRun: &run, Lines: details}, nil
	}
	return &hcmv1.GetPayrollRunResponse{PayrollRun: &run, Lines: nil}, nil
}

func ratDecimal(r *big.Rat) string {
	return r.FloatString(4)
}
