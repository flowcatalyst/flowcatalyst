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
class SetQuotaRequestNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\SetQuotaRequest::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\SetQuotaRequest::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\SetQuotaRequest();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('$schema', $data) && $data['$schema'] !== null) {
            $object->setDollarSchema($data['$schema']);
            unset($data['$schema']);
        }
        elseif (\array_key_exists('$schema', $data) && $data['$schema'] === null) {
            $object->setDollarSchema(null);
            unset($data['$schema']);
        }
        if (\array_key_exists('clientId', $data) && $data['clientId'] !== null) {
            $object->setClientId($data['clientId']);
            unset($data['clientId']);
        }
        elseif (\array_key_exists('clientId', $data) && $data['clientId'] === null) {
            $object->setClientId(null);
            unset($data['clientId']);
        }
        if (\array_key_exists('meter', $data) && $data['meter'] !== null) {
            $object->setMeter($data['meter']);
            unset($data['meter']);
        }
        elseif (\array_key_exists('meter', $data) && $data['meter'] === null) {
            $object->setMeter(null);
            unset($data['meter']);
        }
        if (\array_key_exists('perDay', $data) && $data['perDay'] !== null) {
            $object->setPerDay($data['perDay']);
            unset($data['perDay']);
        }
        elseif (\array_key_exists('perDay', $data) && $data['perDay'] === null) {
            $object->setPerDay(null);
            unset($data['perDay']);
        }
        if (\array_key_exists('perHour', $data) && $data['perHour'] !== null) {
            $object->setPerHour($data['perHour']);
            unset($data['perHour']);
        }
        elseif (\array_key_exists('perHour', $data) && $data['perHour'] === null) {
            $object->setPerHour(null);
            unset($data['perHour']);
        }
        if (\array_key_exists('perMonth', $data) && $data['perMonth'] !== null) {
            $object->setPerMonth($data['perMonth']);
            unset($data['perMonth']);
        }
        elseif (\array_key_exists('perMonth', $data) && $data['perMonth'] === null) {
            $object->setPerMonth(null);
            unset($data['perMonth']);
        }
        foreach ($data as $key => $value) {
            if (preg_match('/.*/', (string) $key)) {
                $object[$key] = $value;
            }
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        $dataArray['clientId'] = $data->getClientId();
        $dataArray['meter'] = $data->getMeter();
        if ($data->isInitialized('perDay') && null !== $data->getPerDay()) {
            $dataArray['perDay'] = $data->getPerDay();
        }
        if ($data->isInitialized('perHour') && null !== $data->getPerHour()) {
            $dataArray['perHour'] = $data->getPerHour();
        }
        if ($data->isInitialized('perMonth') && null !== $data->getPerMonth()) {
            $dataArray['perMonth'] = $data->getPerMonth();
        }
        foreach ($data->additionalPropertyEntries() as $key => $value) {
            if (preg_match('/.*/', (string) $key)) {
                $dataArray[$key] = $value;
            }
        }
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\SetQuotaRequest::class => false];
    }
}