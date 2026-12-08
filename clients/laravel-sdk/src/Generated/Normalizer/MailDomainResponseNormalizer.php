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
class MailDomainResponseNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\MailDomainResponse::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\MailDomainResponse::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\MailDomainResponse();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('ownershipFound', $data) && \is_int($data['ownershipFound'])) {
            $data['ownershipFound'] = (bool) $data['ownershipFound'];
        }
        if (\array_key_exists('$schema', $data) && $data['$schema'] !== null) {
            $object->setDollarSchema($data['$schema']);
        }
        elseif (\array_key_exists('$schema', $data) && $data['$schema'] === null) {
            $object->setDollarSchema(null);
        }
        if (\array_key_exists('checkedAt', $data) && $data['checkedAt'] !== null) {
            $date = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['checkedAt']);
            if (false === $date) {
                if (is_string($data['checkedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['checkedAt'])) {
                    try {
                        $date = new \DateTime($data['checkedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['checkedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['checkedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setCheckedAt($date);
        }
        elseif (\array_key_exists('checkedAt', $data) && $data['checkedAt'] === null) {
            $object->setCheckedAt(null);
        }
        if (\array_key_exists('clientId', $data) && $data['clientId'] !== null) {
            $object->setClientId($data['clientId']);
        }
        elseif (\array_key_exists('clientId', $data) && $data['clientId'] === null) {
            $object->setClientId(null);
        }
        if (\array_key_exists('domain', $data) && $data['domain'] !== null) {
            $object->setDomain($data['domain']);
        }
        elseif (\array_key_exists('domain', $data) && $data['domain'] === null) {
            $object->setDomain(null);
        }
        if (\array_key_exists('id', $data) && $data['id'] !== null) {
            $object->setId($data['id']);
        }
        elseif (\array_key_exists('id', $data) && $data['id'] === null) {
            $object->setId(null);
        }
        if (\array_key_exists('ownershipFound', $data) && $data['ownershipFound'] !== null) {
            $object->setOwnershipFound($data['ownershipFound']);
        }
        elseif (\array_key_exists('ownershipFound', $data) && $data['ownershipFound'] === null) {
            $object->setOwnershipFound(null);
        }
        if (\array_key_exists('providers', $data) && $data['providers'] !== null) {
            $values = new \FlowCatalyst\Generated\Runtime\JsonObject();
            foreach ($data['providers'] as $key => $value) {
                $values[$key] = $value;
            }
            $object->setProviders($values);
        }
        elseif (\array_key_exists('providers', $data) && $data['providers'] === null) {
            $object->setProviders(null);
        }
        if (\array_key_exists('records', $data) && $data['records'] !== null) {
            $values_1 = [];
            foreach ($data['records'] as $value_1) {
                $values_1[] = $this->denormalizer->denormalize($value_1, \FlowCatalyst\Generated\Model\DNSRecord::class, 'json', $context);
            }
            $object->setRecords($values_1);
        }
        elseif (\array_key_exists('records', $data) && $data['records'] === null) {
            $object->setRecords(null);
        }
        if (\array_key_exists('status', $data) && $data['status'] !== null) {
            $object->setStatus($data['status']);
        }
        elseif (\array_key_exists('status', $data) && $data['status'] === null) {
            $object->setStatus(null);
        }
        if (\array_key_exists('verifiedAt', $data) && $data['verifiedAt'] !== null) {
            $date_1 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['verifiedAt']);
            if (false === $date_1) {
                if (is_string($data['verifiedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['verifiedAt'])) {
                    try {
                        $date_1 = new \DateTime($data['verifiedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['verifiedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['verifiedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setVerifiedAt($date_1);
        }
        elseif (\array_key_exists('verifiedAt', $data) && $data['verifiedAt'] === null) {
            $object->setVerifiedAt(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        if ($data->isInitialized('checkedAt') && null !== $data->getCheckedAt()) {
            $dataArray['checkedAt'] = $data->getCheckedAt()->format('Y-m-d\TH:i:sP');
        }
        if ($data->isInitialized('clientId') && null !== $data->getClientId()) {
            $dataArray['clientId'] = $data->getClientId();
        }
        $dataArray['domain'] = $data->getDomain();
        $dataArray['id'] = $data->getId();
        $dataArray['ownershipFound'] = $data->getOwnershipFound();
        $values = new \FlowCatalyst\Generated\Runtime\JsonObject();
        foreach ($data->getProviders() as $key => $value) {
            $values[$key] = $value;
        }
        $dataArray['providers'] = $values;
        $values_1 = [];
        foreach ($data->getRecords() as $value_1) {
            $values_1[] = $value_1 === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($value_1, 'json', $context));
        }
        $dataArray['records'] = $values_1;
        $dataArray['status'] = $data->getStatus();
        if ($data->isInitialized('verifiedAt') && null !== $data->getVerifiedAt()) {
            $dataArray['verifiedAt'] = $data->getVerifiedAt()->format('Y-m-d\TH:i:sP');
        }
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\MailDomainResponse::class => false];
    }
}