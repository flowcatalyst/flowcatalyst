// Package mail is the platform's half of applications' outbound mail (docs/mail-spec.md; the
// framework's contract docs/contracts/mail.md): the record of what applications sent, the controls
// that decide whether each delivery goes out (pausing, repeat protection, the suppression list,
// the per-recipient cap, limits counted on metering's counters, the surge pause, the sandbox),
// the sender loop that hands deliveries to the providers with failover, the provider callbacks,
// and the outcome events addressed to the sending application.
package mail
