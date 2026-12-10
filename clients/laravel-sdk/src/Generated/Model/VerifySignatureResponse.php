<?php

namespace FlowCatalyst\Generated\Model;

class VerifySignatureResponse
{
    /**
     * @var array
     */
    protected $initialized = [];
    public function isInitialized($property): bool
    {
        return array_key_exists($property, $this->initialized);
    }
    /**
     * A URL to the JSON Schema for this object.
     *
     * @var string|null
     */
    protected $dollarSchema;
    /**
     * Cryptographic algorithms verified
     *
     * @var list<string>|null
     */
    protected $algorithms;
    /**
     * Base64-encoded extracted inner content for attached bundles (.p7m, inline PGP, or attached fcsig-v1 signed ZIP)
     *
     * @var string|null
     */
    protected $contentBase64;
    /**
     * Signature format that was verified (fcsig-v1, cms, or pgp)
     *
     * @var string|null
     */
    protected $format;
    /**
     * True when both a classical and post-quantum (ML-DSA-65) signature verified
     *
     * @var bool|null
     */
    protected $hybrid;
    /**
     * Verified signer identity (manifest issuer, X.509 subject, or OpenPGP identity/fingerprint)
     *
     * @var string|null
     */
    protected $signerIdentity;
    /**
     * True when the cryptographic signature and policy checks succeeded
     *
     * @var bool|null
     */
    protected $valid;
    /**
     * A URL to the JSON Schema for this object.
     *
     * @return string|null
     */
    public function getDollarSchema(): ?string
    {
        return $this->dollarSchema;
    }
    /**
     * A URL to the JSON Schema for this object.
     *
     * @param string|null $dollarSchema
     *
     * @return self
     */
    public function setDollarSchema(?string $dollarSchema): self
    {
        $this->initialized['dollarSchema'] = true;
        $this->dollarSchema = $dollarSchema;
        return $this;
    }
    /**
     * Cryptographic algorithms verified
     *
     * @return list<string>|null
     */
    public function getAlgorithms(): ?array
    {
        return $this->algorithms;
    }
    /**
     * Cryptographic algorithms verified
     *
     * @param list<string>|null $algorithms
     *
     * @return self
     */
    public function setAlgorithms(?array $algorithms): self
    {
        $this->initialized['algorithms'] = true;
        $this->algorithms = $algorithms;
        return $this;
    }
    /**
     * Base64-encoded extracted inner content for attached bundles (.p7m, inline PGP, or attached fcsig-v1 signed ZIP)
     *
     * @return string|null
     */
    public function getContentBase64(): ?string
    {
        return $this->contentBase64;
    }
    /**
     * Base64-encoded extracted inner content for attached bundles (.p7m, inline PGP, or attached fcsig-v1 signed ZIP)
     *
     * @param string|null $contentBase64
     *
     * @return self
     */
    public function setContentBase64(?string $contentBase64): self
    {
        $this->initialized['contentBase64'] = true;
        $this->contentBase64 = $contentBase64;
        return $this;
    }
    /**
     * Signature format that was verified (fcsig-v1, cms, or pgp)
     *
     * @return string|null
     */
    public function getFormat(): ?string
    {
        return $this->format;
    }
    /**
     * Signature format that was verified (fcsig-v1, cms, or pgp)
     *
     * @param string|null $format
     *
     * @return self
     */
    public function setFormat(?string $format): self
    {
        $this->initialized['format'] = true;
        $this->format = $format;
        return $this;
    }
    /**
     * True when both a classical and post-quantum (ML-DSA-65) signature verified
     *
     * @return bool|null
     */
    public function getHybrid(): ?bool
    {
        return $this->hybrid;
    }
    /**
     * True when both a classical and post-quantum (ML-DSA-65) signature verified
     *
     * @param bool|null $hybrid
     *
     * @return self
     */
    public function setHybrid(?bool $hybrid): self
    {
        $this->initialized['hybrid'] = true;
        $this->hybrid = $hybrid;
        return $this;
    }
    /**
     * Verified signer identity (manifest issuer, X.509 subject, or OpenPGP identity/fingerprint)
     *
     * @return string|null
     */
    public function getSignerIdentity(): ?string
    {
        return $this->signerIdentity;
    }
    /**
     * Verified signer identity (manifest issuer, X.509 subject, or OpenPGP identity/fingerprint)
     *
     * @param string|null $signerIdentity
     *
     * @return self
     */
    public function setSignerIdentity(?string $signerIdentity): self
    {
        $this->initialized['signerIdentity'] = true;
        $this->signerIdentity = $signerIdentity;
        return $this;
    }
    /**
     * True when the cryptographic signature and policy checks succeeded
     *
     * @return bool|null
     */
    public function getValid(): ?bool
    {
        return $this->valid;
    }
    /**
     * True when the cryptographic signature and policy checks succeeded
     *
     * @param bool|null $valid
     *
     * @return self
     */
    public function setValid(?bool $valid): self
    {
        $this->initialized['valid'] = true;
        $this->valid = $valid;
        return $this;
    }
}