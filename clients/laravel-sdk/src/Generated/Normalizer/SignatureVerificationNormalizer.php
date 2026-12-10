<?php

namespace FlowCatalyst\Generated\Normalizer;

use Jane\Component\JsonSchemaRuntime\Reference;
use FlowCatalyst\Generated\Runtime\Normalizer\CheckArray;
use FlowCatalyst\Generated\Runtime\Normalizer\ValidatorTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\NormalizerInterface;
class SignatureVerificationNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\SignatureVerification::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\SignatureVerification::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\SignatureVerification();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('allowLegacySha1', $data) && \is_int($data['allowLegacySha1'])) {
            $data['allowLegacySha1'] = (bool) $data['allowLegacySha1'];
        }
        if (\array_key_exists('attached', $data) && \is_int($data['attached'])) {
            $data['attached'] = (bool) $data['attached'];
        }
        if (\array_key_exists('trustAsCa', $data) && \is_int($data['trustAsCa'])) {
            $data['trustAsCa'] = (bool) $data['trustAsCa'];
        }
        if (\array_key_exists('allowLegacySha1', $data) && $data['allowLegacySha1'] !== null) {
            $object->setAllowLegacySha1($data['allowLegacySha1']);
        }
        elseif (\array_key_exists('allowLegacySha1', $data) && $data['allowLegacySha1'] === null) {
            $object->setAllowLegacySha1(null);
        }
        if (\array_key_exists('attached', $data) && $data['attached'] !== null) {
            $object->setAttached($data['attached']);
        }
        elseif (\array_key_exists('attached', $data) && $data['attached'] === null) {
            $object->setAttached(null);
        }
        if (\array_key_exists('detachedSuffix', $data) && $data['detachedSuffix'] !== null) {
            $object->setDetachedSuffix($data['detachedSuffix']);
        }
        elseif (\array_key_exists('detachedSuffix', $data) && $data['detachedSuffix'] === null) {
            $object->setDetachedSuffix(null);
        }
        if (\array_key_exists('expectedIssuer', $data) && $data['expectedIssuer'] !== null) {
            $object->setExpectedIssuer($data['expectedIssuer']);
        }
        elseif (\array_key_exists('expectedIssuer', $data) && $data['expectedIssuer'] === null) {
            $object->setExpectedIssuer(null);
        }
        if (\array_key_exists('expectedPurpose', $data) && $data['expectedPurpose'] !== null) {
            $object->setExpectedPurpose($data['expectedPurpose']);
        }
        elseif (\array_key_exists('expectedPurpose', $data) && $data['expectedPurpose'] === null) {
            $object->setExpectedPurpose(null);
        }
        if (\array_key_exists('format', $data) && $data['format'] !== null) {
            $object->setFormat($data['format']);
        }
        elseif (\array_key_exists('format', $data) && $data['format'] === null) {
            $object->setFormat(null);
        }
        if (\array_key_exists('jwksUrl', $data) && $data['jwksUrl'] !== null) {
            $object->setJwksUrl($data['jwksUrl']);
        }
        elseif (\array_key_exists('jwksUrl', $data) && $data['jwksUrl'] === null) {
            $object->setJwksUrl(null);
        }
        if (\array_key_exists('pinFingerprint', $data) && $data['pinFingerprint'] !== null) {
            $object->setPinFingerprint($data['pinFingerprint']);
        }
        elseif (\array_key_exists('pinFingerprint', $data) && $data['pinFingerprint'] === null) {
            $object->setPinFingerprint(null);
        }
        if (\array_key_exists('policy', $data) && $data['policy'] !== null) {
            $object->setPolicy($data['policy']);
        }
        elseif (\array_key_exists('policy', $data) && $data['policy'] === null) {
            $object->setPolicy(null);
        }
        if (\array_key_exists('trustAsCa', $data) && $data['trustAsCa'] !== null) {
            $object->setTrustAsCa($data['trustAsCa']);
        }
        elseif (\array_key_exists('trustAsCa', $data) && $data['trustAsCa'] === null) {
            $object->setTrustAsCa(null);
        }
        if (\array_key_exists('trustSecret', $data) && $data['trustSecret'] !== null) {
            $object->setTrustSecret($this->denormalizer->denormalize($data['trustSecret'], \FlowCatalyst\Generated\Model\SecretRef::class, 'json', $context));
        }
        elseif (\array_key_exists('trustSecret', $data) && $data['trustSecret'] === null) {
            $object->setTrustSecret(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        if ($data->isInitialized('allowLegacySha1') && null !== $data->getAllowLegacySha1()) {
            $dataArray['allowLegacySha1'] = $data->getAllowLegacySha1();
        }
        if ($data->isInitialized('attached') && null !== $data->getAttached()) {
            $dataArray['attached'] = $data->getAttached();
        }
        if ($data->isInitialized('detachedSuffix') && null !== $data->getDetachedSuffix()) {
            $dataArray['detachedSuffix'] = $data->getDetachedSuffix();
        }
        if ($data->isInitialized('expectedIssuer') && null !== $data->getExpectedIssuer()) {
            $dataArray['expectedIssuer'] = $data->getExpectedIssuer();
        }
        if ($data->isInitialized('expectedPurpose') && null !== $data->getExpectedPurpose()) {
            $dataArray['expectedPurpose'] = $data->getExpectedPurpose();
        }
        $dataArray['format'] = $data->getFormat();
        if ($data->isInitialized('jwksUrl') && null !== $data->getJwksUrl()) {
            $dataArray['jwksUrl'] = $data->getJwksUrl();
        }
        if ($data->isInitialized('pinFingerprint') && null !== $data->getPinFingerprint()) {
            $dataArray['pinFingerprint'] = $data->getPinFingerprint();
        }
        if ($data->isInitialized('policy') && null !== $data->getPolicy()) {
            $dataArray['policy'] = $data->getPolicy();
        }
        if ($data->isInitialized('trustAsCa') && null !== $data->getTrustAsCa()) {
            $dataArray['trustAsCa'] = $data->getTrustAsCa();
        }
        if ($data->isInitialized('trustSecret') && null !== $data->getTrustSecret()) {
            $dataArray['trustSecret'] = $data->getTrustSecret() === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($data->getTrustSecret(), 'json', $context));
        }
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\SignatureVerification::class => false];
    }
}