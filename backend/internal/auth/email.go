package auth

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"strings"
	"time"
)

const mailTimeout = 15 * time.Second

type MailConfig struct {
	Host     string
	Port     string
	Username string
	Password string
	From     string
	BaseURL  string
}

func (c MailConfig) enabled() bool { return c.Host != "" }

func (c MailConfig) sendPasswordReset(to, token string) error {
	from, err := mail.ParseAddress(c.From)
	if err != nil {
		return fmt.Errorf("invalid configured sender")
	}
	toAddress, err := mail.ParseAddress(to)
	if err != nil {
		return fmt.Errorf("invalid recipient")
	}
	resetLink := strings.TrimRight(c.BaseURL, "/") + "/reset-password.html?token=" + url.QueryEscape(token)
	message := "To: " + toAddress.String() + "\r\n" +
		"From: " + from.String() + "\r\n" +
		"Subject: Nakkada Mission Hospital password reset\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=UTF-8\r\n\r\n" +
		"A password reset was requested for your hospital account.\r\n\r\n" +
		"Use the following one-time link within 15 minutes to choose a new password:\r\n" + resetLink + "\r\n\r\n" +
		"If you did not request this, you can ignore this message.\r\n"

	address := net.JoinHostPort(c.Host, c.Port)
	connection, err := net.DialTimeout("tcp", address, mailTimeout)
	if err != nil {
		return fmt.Errorf("connect to mail server")
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(mailTimeout)); err != nil {
		return fmt.Errorf("set mail connection timeout")
	}
	client, err := smtp.NewClient(connection, c.Host)
	if err != nil {
		return fmt.Errorf("initialize mail session")
	}
	defer client.Close()

	if ok, _ := client.Extension("STARTTLS"); !ok {
		return fmt.Errorf("mail server does not support required TLS")
	}
	if err := client.StartTLS(&tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}); err != nil {
		return fmt.Errorf("start secure mail session")
	}
	if err := client.Auth(smtp.PlainAuth("", c.Username, c.Password, c.Host)); err != nil {
		return fmt.Errorf("authenticate mail server")
	}
	if err := client.Mail(from.Address); err != nil {
		return fmt.Errorf("set mail sender")
	}
	if err := client.Rcpt(toAddress.Address); err != nil {
		return fmt.Errorf("set mail recipient")
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("start mail content")
	}
	if _, err := io.WriteString(writer, message); err != nil {
		_ = writer.Close()
		return fmt.Errorf("write mail content")
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("send mail content")
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("close mail session")
	}
	return nil
}
